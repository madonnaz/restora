package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/jobs"
	"github.com/madonnaz/restora/internal/observability"
	"github.com/madonnaz/restora/internal/run"
	"github.com/madonnaz/restora/internal/scheduler"
	"github.com/madonnaz/restora/pkg/checks"
	"github.com/madonnaz/restora/pkg/report"
	batch "k8s.io/api/batch/v1"
	v "k8s.io/api/core/v1"
	ae "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

type Controller struct {
	client.Client
	recorder  events.EventRecorder
	reader    client.Reader
	Config    jobs.Settings
	Image, SA string
}

var poll = ctrl.Result{RequeueAfter: 3 * time.Second}

func (c *Controller) Setup(mgr ctrl.Manager) error {
	c.reader = mgr.GetAPIReader()
	c.recorder = mgr.GetEventRecorder("restora")
	for _, obj := range []client.Object{&api.BackupPolicy{}, &api.BackupStorage{}, &api.Backup{}, &api.Verification{}, &api.Restore{}} {
		err := ctrl.NewControllerManagedBy(mgr).For(obj).Complete(reconcile.Func(func(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
			x := obj.DeepCopyObject().(client.Object)
			if err := c.Get(ctx, req.NamespacedName, x); err != nil {
				if _, ok := x.(*api.BackupPolicy); ok && ae.IsNotFound(err) {
					observability.Forget(req.Namespace, req.Name)
				}
				return ctrl.Result{}, client.IgnoreNotFound(err)
			}
			if !x.GetDeletionTimestamp().IsZero() {
				if _, ok := x.(*api.BackupPolicy); ok {
					observability.Forget(req.Namespace, req.Name)
				}
				return ctrl.Result{}, nil
			}
			switch o := x.(type) {
			case *api.BackupPolicy:
				return c.policy(ctx, o)
			case *api.BackupStorage:
				return c.storage(ctx, o)
			case *api.Backup:
				return c.operation(ctx, o, &o.Status.OperationStatus)
			case *api.Verification:
				return c.operation(ctx, o, &o.Status.OperationStatus)
			case *api.Restore:
				return c.operation(ctx, o, &o.Status.OperationStatus)
			}
			return ctrl.Result{}, nil
		}))
		if err != nil {
			return err
		}
	}
	return nil
}
func condition(s *api.CommonStatus, gen int64, kind, value, why string) {
	s.ObservedGeneration = gen
	meta.SetStatusCondition(&s.Conditions, m.Condition{Type: kind, Status: m.ConditionStatus(value), Reason: why, Message: why, ObservedGeneration: gen})
}
func key(o client.Object, name string) client.ObjectKey {
	return client.ObjectKey{Namespace: o.GetNamespace(), Name: name}
}
func done(phase string) bool {
	return phase == "Succeeded" || phase == "Failed" || phase == "OutcomeUnknown"
}
func (c *Controller) save(ctx context.Context, x client.Object) (ctrl.Result, error) {
	return poll, c.Status().Update(ctx, x)
}
func (c *Controller) image(major string) string {
	if major == "percona" {
		return c.Config.Runners.Percona
	}
	if major == "" {
		major = "17"
	}
	if image := c.Config.Runners.Postgres[major]; image != "" {
		return image
	}
	return strings.ReplaceAll(c.Image, "%s", major)
}
func merge(base, override *v.ResourceRequirements) *v.ResourceRequirements {
	if base == nil {
		return override
	}
	r := base.DeepCopy()
	if override == nil {
		return r
	}
	if r.Requests == nil {
		r.Requests = v.ResourceList{}
	}
	if r.Limits == nil {
		r.Limits = v.ResourceList{}
	}
	for k, x := range override.Requests {
		r.Requests[k] = x
	}
	for k, x := range override.Limits {
		r.Limits[k] = x
	}
	return r
}
func options(base, custom api.VerificationOptions) api.VerificationOptions {
	if custom.Timeout != "" {
		base.Timeout = custom.Timeout
	}
	if custom.CheckTimeout != "" {
		base.CheckTimeout = custom.CheckTimeout
	}
	if custom.RetryDelay != "" {
		base.RetryDelay = custom.RetryDelay
	}
	if custom.Retries != nil {
		base.Retries = custom.Retries
	}
	if custom.Scratch != nil {
		base.Scratch = custom.Scratch
	}
	base.Resources = merge(base.Resources, custom.Resources)
	if len(custom.Checks) > 0 {
		base.Checks = custom.Checks
	}
	return base
}

func (c *Controller) direct() client.Reader {
	if c.reader != nil {
		return c.reader
	}
	return c.Client
}

var errBusy = errors.New("ConcurrencyLimitReached")

func (c *Controller) job(ctx context.Context, x client.Object, name string, t run.Task, opt api.VerificationOptions, remaining time.Duration) (*run.Outcome, error) {
	return c.jobWithImage(ctx, x, name, t, opt, remaining, c.image(t.Major))
}

func (c *Controller) jobWithImage(ctx context.Context, x client.Object, name string, t run.Task, opt api.VerificationOptions, remaining time.Duration, image string) (*run.Outcome, error) {
	var j batch.Job
	err := c.direct().Get(ctx, key(x, name), &j)
	if ae.IsNotFound(err) {
		if t.Operation == "prune" && t.Prune == nil {
			return nil, errors.New("PruneJobMissing")
		}
		if r, ok := x.(*api.Restore); ok && r.Status.JobRef != "" {
			out := new(run.Outcome)
			out.Operation = t.Operation
			out.Reason = "OutcomeUnknown"
			return out, nil
		}
		built, err := c.Config.Build(name, x.GetNamespace(), image, c.SA, t, opt, remaining)
		if err != nil {
			return nil, err
		}
		group := built.Labels["restora.sh/job"]
		var list batch.JobList
		if err = c.List(ctx, &list, client.MatchingLabels{"restora.sh/job": group}); err != nil {
			return nil, err
		}
		active := 0
		for i := range list.Items {
			old := &list.Items[i]
			if old.Status.Succeeded > 0 || old.Status.Failed > 0 || old.DeletionTimestamp != nil {
				continue
			}
			active++
			if t.PolicyUID != "" && t.PolicyUID == old.Labels["restora.sh/policy-uid"] {
				return nil, errBusy
			}
		}
		if n := c.Config.Concurrency[group]; n > 0 && active >= n {
			return nil, errBusy
		}
		if err = ctrl.SetControllerReference(x, built, c.Scheme()); err != nil {
			return nil, err
		}
		built.OwnerReferences[0].BlockOwnerDeletion = ptr.To(false)
		return nil, c.Create(ctx, built)
	}
	if err != nil {
		return nil, err
	}
	if !m.IsControlledBy(&j, x) {
		return nil, errors.New("OwnerMismatch")
	}
	finished := false
	for _, cond := range j.Status.Conditions {
		if cond.Status == v.ConditionTrue && (cond.Type == batch.JobComplete || cond.Type == batch.JobFailed) {
			finished = true
		}
	}
	if !finished {
		return nil, nil
	}
	var pods v.PodList
	if err = c.direct().List(ctx, &pods, client.InNamespace(j.Namespace), client.MatchingLabels{"batch.kubernetes.io/job-name": j.Name}); err != nil {
		return nil, err
	}
	var out, download run.Outcome
	seenPod := false
	for i := range pods.Items {
		p := &pods.Items[i]
		if !m.IsControlledBy(p, &j) {
			continue
		}
		// Even with backoffLimit=0, Kubernetes can create a replacement
		// Pod. Never splice an artifact from one attempt into another result.
		if seenPod {
			out, download = run.Outcome{}, run.Outcome{}
			break
		}
		seenPod = true
		for _, sc := range append(p.Status.InitContainerStatuses, p.Status.ContainerStatuses...) {
			term := sc.State.Terminated
			if term == nil {
				continue
			}
			var r run.Outcome
			if json.Unmarshal([]byte(term.Message), &r) != nil || r.Version != 1 || r.Operation != t.Operation || r.Success != (term.ExitCode == 0) {
				continue
			}
			if sc.Name != "runner" && sc.Name != "fetch" {
				continue
			}
			if sc.Name == "fetch" && r.Success && t.Operation == "verify" {
				download = r
				continue
			}
			if _, err := report.Parse([]byte(term.Message)); err != nil {
				continue
			}
			out = r
		}
	}
	if out.Version == 0 || t.Operation == "verify" && out.Success && (download.Artifact == nil || out.Summary == nil || out.Summary.Total != len(t.Checks) || !matchesExecutedChecks(t.Checks, out.ChecksDigest)) {
		out = run.Outcome{Result: report.Result{Version: 1, Operation: t.Operation, Stage: "CollectingResult", Reason: "ResultMissing"}}
		if t.Operation == "restore" {
			out.Reason = "OutcomeUnknown"
		}
	}
	if download.Artifact != nil {
		out.Artifact = download.Artifact
		out.ComputedOnly = download.ComputedOnly
		if out.Success && j.Status.Succeeded > 0 && (t.Format == "xbcloud" || t.Format == "xbstream") {
			out.Artifact.Scope = "full"
		}
		out.LastModified = download.LastModified
		out.DownloadDuration = download.DownloadDuration
	}
	if j.Status.Succeeded == 0 && out.Success {
		out.Success = false
		out.Reason = "JobFailed"
		if t.Operation == "restore" {
			out.Reason = "OutcomeUnknown"
		}
	}
	return &out, nil
}
func (c *Controller) ttl(ctx context.Context, o client.Object, name string, success bool) {
	if name == "" {
		return
	}
	var j batch.Job
	if c.Get(ctx, key(o, name), &j) != nil || !m.IsControlledBy(&j, o) || j.Spec.TTLSecondsAfterFinished != nil {
		return
	}
	d := scheduler.Duration(api.Duration(c.Config.Cleanup.FailedJobTTL), 24*time.Hour)
	if success {
		d = scheduler.Duration(api.Duration(c.Config.Cleanup.SuccessfulJobTTL), time.Hour)
	}
	j.Spec.TTLSecondsAfterFinished = ptr.To(int32(d.Seconds()))
	if err := c.Update(ctx, &j); err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "set job TTL")
	}
}
func (c *Controller) storage(ctx context.Context, o *api.BackupStorage) (ctrl.Result, error) {
	interval := scheduler.Duration(api.Duration(c.Config.Storage.HealthCheckInterval), 30*time.Minute)
	now := m.Now()
	if o.Status.ObservedGeneration == o.Generation && o.Status.LastCheckedAt != nil && time.Since(o.Status.LastCheckedAt.Time) < interval {
		return ctrl.Result{RequeueAfter: time.Until(o.Status.LastCheckedAt.Add(interval))}, nil
	}
	name := fmt.Sprintf("inspect-%s-%d", o.UID, o.Generation)
	if o.Status.LastCheckedAt != nil {
		name += fmt.Sprintf("-%d", o.Status.LastCheckedAt.Unix())
	}
	t := run.Task{Operation: "inspect", UID: string(o.UID), S3: o.Spec.S3.S3, Prefix: string(o.Spec.S3.Prefix), ReadOnly: true}
	out, e := c.job(ctx, o, name, t, c.Config.Defaults["inspect"], 2*time.Minute)
	if errors.Is(e, errBusy) {
		return poll, nil
	}
	if e != nil {
		return poll, e
	}
	if out == nil {
		return poll, nil
	}
	o.Status.LastCheckedAt = &now
	val, reason := "False", out.Reason
	if out.Success {
		val = "True"
		reason = "StorageAccessible"
		o.Status.LastSuccessfulCheckAt = &now
	} else if reason == "AccessUnconfirmed" {
		val = "Unknown"
	}
	condition(&o.Status.CommonStatus, o.Generation, "Ready", val, reason)
	r, e := c.save(ctx, o)
	if e == nil {
		c.ttl(ctx, o, name, out.Success)
	}
	return r, e
}

func (c *Controller) bind(ctx context.Context, o client.Object, s api.Storage, def string, t *run.Task) (*api.BackupStorage, error) {
	t.Prefix = string(s.Prefix)
	if t.Prefix == "" {
		t.Prefix = def
	}
	if s.S3 != nil {
		t.S3 = *s.S3
		return nil, nil
	}
	var storage api.BackupStorage
	if err := c.direct().Get(ctx, key(o, string(s.Ref)), &storage); err != nil {
		if ae.IsNotFound(err) {
			return nil, errors.New("StorageNotFound")
		}
		return nil, err
	}
	if storage.DeletionTimestamp != nil {
		return nil, errors.New("StorageNotFound")
	}
	if storage.Spec.AccessMode == "ReadOnly" {
		t.ReadOnly = true
	}
	t.S3 = storage.Spec.S3.S3
	if root := strings.TrimSuffix(string(storage.Spec.S3.Prefix), "/"); root != "" {
		t.Prefix = root + "/" + t.Prefix
	}
	return &storage, nil
}

func equal(a, b any) bool { return reflect.DeepEqual(a, b) }

// Match the effective list, including any extra manual assertions, before
// recording success under the policy digest. No digest is needed for zero rules.
func matchesExecutedChecks(required []api.Check, digest string) bool {
	if digest == "" {
		return len(required) == 0
	}
	var executed []checks.Check
	data, err := json.Marshal(required)
	return err == nil && json.Unmarshal(data, &executed) == nil && checks.Digest(executed) == digest
}
