package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/madonnaz/restora/internal/observability"
	"net/url"
	"strings"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/run"
	"github.com/madonnaz/restora/internal/scheduler"
	"github.com/madonnaz/restora/pkg/storage/s3"
	v "k8s.io/api/core/v1"
	ae "k8s.io/apimachinery/pkg/api/errors"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type plan struct {
	RulesDigest   string
	RunnerProfile string
	RunnerImage   string
	Task          run.Task
	Options       api.VerificationOptions
	Snapshot      *api.Snapshot
}

func snapshot(b *api.Backup) *api.Snapshot {
	s := &api.Snapshot{Name: b.Name, UID: string(b.UID), CreatedAt: b.Status.StartedAt, CompletedAt: b.Status.CompletedAt, Artifact: b.Status.Artifact}
	if a := b.Status.Artifact; a != nil {
		s.SizeBytes = a.SizeBytes
		s.Scope = a.Scope
	}
	if v := b.Status.Verification; v != nil {
		s.Verification = map[string]string{"Succeeded": "True", "Failed": "False"}[v.Phase]
		if s.Verification == "" {
			s.Verification = "Pending"
		}
	}
	return s
}
func (c *Controller) resolve(ctx context.Context, o client.Object, p *plan) error {
	t := &p.Task
	t.UID = string(o.GetUID())
	var policy, backup api.Name
	var artifact *api.ArtifactRef
	var target *api.Connection
	var settings api.VerificationOptions
	switch x := o.(type) {
	case *api.Backup:
		policy = x.Spec.PolicyRef
		t.Operation = "backup"
	case *api.Verification:
		policy = x.Spec.PolicyRef
		backup = x.Spec.BackupRef
		artifact = x.Spec.Artifact
		t.Operation = "verify"
		settings = x.Spec.VerificationOptions
	case *api.Restore:
		policy = x.Spec.PolicyRef
		backup = x.Spec.BackupRef
		artifact = x.Spec.Artifact
		t.Operation = "restore"
		target = &x.Spec.Target.Postgres
		settings.Timeout = x.Spec.Timeout
		t.Postgres = &api.Postgres{Connection: *target}
	}
	group := t.Operation
	if group == "verify" {
		group = "verification"
	}
	p.Options = options(c.Config.Defaults[group], settings)
	defer func() { t.Checks = p.Options.Checks; t.CheckTimeout = p.Options.CheckTimeout }()
	if artifact != nil {
		t.ReadOnly = true
		t.Key = string(artifact.Path)
		if err := c.externalEngine(t, artifact.ExternalFormat, p.Options); err != nil {
			return err
		}
		t.VersionID = string(artifact.VersionID)
		t.SHA256 = string(artifact.SHA256)
		t.Format = artifact.Format
		t.Compression = artifact.Compression
		if _, err := c.bind(ctx, o, api.Storage{Ref: artifact.StorageRef}, "", t); err != nil {
			return err
		}
		p.Snapshot = &api.Snapshot{Artifact: &api.Artifact{URI: (&url.URL{Scheme: "s3", Host: string(t.S3.Bucket), Path: "/" + t.Prefix + t.Key}).String(), Format: t.Format, Scope: "unknown", VersionID: t.VersionID, Checksum: &api.Hash{Algorithm: "sha256", Value: t.SHA256}}}
		return nil
	}
	var b api.Backup
	if backup != "" {
		if err := c.direct().Get(ctx, key(o, string(backup)), &b); err != nil {
			if !ae.IsNotFound(err) {
				return err
			}
			return errors.New("BackupNotFound")
		}
		if u := o.GetLabels()["restora.sh/backup-uid"]; u != "" && u != string(b.UID) {
			return errors.New("BackupReplaced")
		}
		policy = b.Spec.PolicyRef
	}
	var pol api.BackupPolicy
	if err := c.direct().Get(ctx, key(o, string(policy)), &pol); err != nil {
		if !ae.IsNotFound(err) {
			return err
		}
		return errors.New("PolicyNotFound")
	}
	if pol.DeletionTimestamp != nil {
		return errors.New("PolicyNotFound")
	}
	if id := o.GetLabels()["restora.sh/policy-uid"]; id != "" && id != string(pol.UID) {
		return errors.New("PolicyReplaced")
	}
	if backup != "" && b.Status.PolicyUID != string(pol.UID) {
		return errors.New("PolicyReplaced")
	}
	t.Policy = pol.Name
	t.PolicyUID = string(pol.UID)
	if backup != "" {
		t.BackupUID = string(b.UID)
	}
	spec := pol.Spec
	prefix := pol.Name
	if spec.Source.ExistingBackups != nil {
		prefix = ""
	}
	storage, err := c.bind(ctx, o, spec.Storage, prefix, t)
	if err != nil {
		return err
	}
	digest := RulesDigest(&pol, storage)
	if digest == "" {
		return errors.New("StorageChanged")
	}
	if t.Operation == "verify" {
		p.RulesDigest = digest
		if spec.Verification != nil {
			p.RunnerProfile = string(spec.Verification.RunnerProfile)
		}
	}
	if t.Operation == "backup" {
		if t.ReadOnly || spec.Source.Postgres == nil {
			return errors.New("ReadOnlyStorage")
		}
		t.Postgres = spec.Source.Postgres
		t.Major = string(t.Postgres.Version)
		if spec.Backup != nil {
			p.Options = options(p.Options, api.VerificationOptions{Execution: spec.Backup.Execution})
		}
		return nil
	}
	if t.Operation == "verify" && spec.Verification != nil {
		// Both policyRef and backupRef must run the policy checks. A manual
		// request can add checks, but cannot replace one with a weaker assertion.
		required := spec.Verification.VerificationOptions
		p.Options = options(options(c.Config.Defaults[group], required), settings)
		if len(required.Checks) > 0 && len(settings.Checks) > 0 {
			byName := make(map[api.Name]api.Check, len(required.Checks))
			for _, check := range required.Checks {
				byName[check.Name] = check
			}
			checks := append([]api.Check(nil), required.Checks...)
			for _, check := range settings.Checks {
				if original, ok := byName[check.Name]; ok {
					if !equal(original, check) {
						return errors.New("PolicyCheckConflict")
					}
					continue
				}
				checks = append(checks, check)
			}
			if len(checks) > 1024 {
				return errors.New("TooManyChecks")
			}
			p.Options.Checks = checks
		}
	}
	if x := spec.Source.ExistingBackups; x != nil {
		for _, check := range p.Options.Checks {
			if check.DataFreshness != nil && check.DataFreshness.RelativeTo == "BackupTime" {
				return errors.New("ReferenceTimeUnknown")
			}
		}
		if target != nil || backup != "" {
			return errors.New("InvalidSource")
		}
		t.ReadOnly = true
		t.Existing = x
		if err := c.externalEngine(t, x.ExternalFormat, p.Options); err != nil {
			return err
		}
		t.Format = x.Format
		t.Compression = x.Compression
		return nil
	}
	var latest map[string]*api.Verification
	if target != nil {
		var checks api.VerificationList
		if err := c.direct().List(ctx, &checks, client.InNamespace(o.GetNamespace())); err != nil {
			return err
		}
		latest = completedChecks(checks.Items, t.PolicyUID)
		// An explicit backup may be restored without verification, but
		// the warning must reflect rechecks even before policy reconciliation.
		if backup != "" {
			v := latest[string(b.UID)]
			b.Status.Verification = nil
			if v != nil {
				phase := "Failed"
				if matchesVerification(&b, v) && currentEvidence(v, digest) {
					phase = "Succeeded"
				}
				b.Status.Verification = &api.BackupVerification{Phase: phase, Ref: v.Name}
			}
		}
	}
	if backup == "" {
		var list api.BackupList
		if err := c.direct().List(ctx, &list, client.InNamespace(o.GetNamespace())); err != nil {
			return err
		}
		for i := range list.Items {
			x := &list.Items[i]
			if x.DeletionTimestamp != nil || unavailable(x) || x.Status.PolicyUID != t.PolicyUID || x.Status.Phase != "Succeeded" || x.Status.StartedAt == nil || x.Status.Artifact == nil {
				continue
			}
			if target != nil {
				v := latest[string(x.UID)]
				if !matchesVerification(x, v) || !currentEvidence(v, digest) {
					continue
				}
				x.Status.Verification = &api.BackupVerification{Phase: "Succeeded", Ref: v.Name}
			}
			if b.UID == "" || newerBackup(x, &b) {
				b = *x
			}
		}
	}
	if target != nil && b.UID == "" {
		return errors.New("NoVerifiedBackup")
	}
	a := b.Status.Artifact
	if b.DeletionTimestamp != nil || unavailable(&b) || b.Status.Phase != "Succeeded" || b.Status.PolicyUID != t.PolicyUID || a == nil || a.Checksum == nil || b.Status.Engine == nil {
		return errors.New("NoMatchingArtifact")
	}
	if t.Prefix != "" {
		t.Prefix = strings.TrimSuffix(t.Prefix, "/") + "/"
	}
	bucket, path, err := s3.ParseURI(a.ManifestURI)
	if err != nil || bucket != string(t.S3.Bucket) || !strings.HasPrefix(path, t.Prefix) {
		return errors.New("StorageChanged")
	}
	t.ManifestKey = strings.TrimPrefix(path, t.Prefix)
	t.BackupUID = string(b.UID)
	t.SHA256 = a.Checksum.Value
	t.VersionID = a.VersionID
	t.Format = a.Format
	t.Major = b.Status.Engine.MajorVersion
	p.Snapshot = snapshot(&b)
	if v := latest[string(b.UID)]; target != nil && matchesVerification(&b, v) && currentEvidence(v, digest) {
		p.Snapshot.RestoreDuration = v.Status.RestoreDuration
		p.Snapshot.Checks = v.Status.Summary
		p.Snapshot.VerifiedAt = v.Status.CompletedAt
	}
	if target != nil && spec.Source.Postgres != nil {
		src := spec.Source.Postgres
		if src.Auth.URLSecretRef != nil && target.Auth.URLSecretRef != nil && src.Auth.URLSecretRef.Name == target.Auth.URLSecretRef.Name || src.Host != "" && src.Host == target.Host && src.Database == target.Database {
			return errors.New("SourceEqualsTarget")
		}
	}
	if t.Operation == "verify" && b.Status.StartedAt != nil {
		t.Started = b.Status.StartedAt.Time
	}
	return nil
}

// Store the immutable, credential-free execution plan before scheduling any Job.
func (c *Controller) loadPlan(ctx context.Context, o client.Object, started bool) (plan, error) {
	var p plan
	var cm v.ConfigMap
	name := "plan-" + string(o.GetUID())
	err := c.direct().Get(ctx, key(o, name), &cm)
	if ae.IsNotFound(err) {
		if started {
			return p, errors.New("PlanMissing")
		}
		if err = c.resolve(ctx, o, &p); err != nil {
			return p, err
		}
		if err = c.selectImage(&p); err != nil {
			return p, err
		}
		data, e := json.Marshal(p)
		if e != nil {
			return p, e
		}
		cm = v.ConfigMap{ObjectMeta: m.ObjectMeta{Name: name, Namespace: o.GetNamespace()}, Immutable: ptr.To(true), Data: map[string]string{"plan": string(data)}}
		if err = ctrl.SetControllerReference(o, &cm, c.Scheme()); err != nil {
			return p, err
		}
		cm.OwnerReferences[0].BlockOwnerDeletion = ptr.To(false)
		return p, c.Create(ctx, &cm)
	}
	if err != nil {
		return p, err
	}
	if !m.IsControlledBy(&cm, o) || json.Unmarshal([]byte(cm.Data["plan"]), &p) != nil || p.Task.UID != string(o.GetUID()) {
		return plan{}, errors.New("InvalidPlan")
	}
	return p, nil
}
func (c *Controller) operation(ctx context.Context, x client.Object, s *api.OperationStatus) (ctrl.Result, error) {
	selectionMu.Lock()
	defer selectionMu.Unlock()
	if done(s.Phase) {
		return ctrl.Result{}, nil
	}
	now := m.Now()
	finish := func(phase, reason string) (ctrl.Result, error) {
		s.NextRetryAt = nil
		s.CompletedAt = &now
		s.Phase = phase
		value := map[string]string{"Succeeded": "True", "Failed": "False", "OutcomeUnknown": "Unknown"}[phase]
		condition(&s.CommonStatus, x.GetGeneration(), "Succeeded", value, reason)
		r, e := c.save(ctx, x)
		if e == nil {
			observability.Completed(x, s)
			if c.recorder != nil {
				kind := "Normal"
				if phase != "Succeeded" {
					kind = "Warning"
				}
				c.recorder.Eventf(x, nil, kind, reason, "Complete", "Operation %s (%s)", phase, reason)
			}
		}
		if e == nil {
			c.ttl(ctx, x, s.JobRef, phase == "Succeeded")
		}
		return r, e
	}
	p, err := c.loadPlan(ctx, x, s.Phase != "")
	if err != nil {
		if ae.IsAlreadyExists(err) || ae.IsTimeout(err) || ae.IsServerTimeout(err) || ae.IsTooManyRequests(err) || ae.IsServiceUnavailable(err) {
			return poll, nil
		}
		if _, ok := x.(*api.Restore); ok && s.JobRef != "" {
			return finish("OutcomeUnknown", "OutcomeUnknown")
		}
		if s.Phase == "" && p.Task.PolicyUID != "" {
			s.PolicyUID = p.Task.PolicyUID
			s.BackupUID = p.Task.BackupUID
		}
		reason := "InvalidPlan"
		if !strings.ContainsAny(err.Error(), " :/") {
			reason = err.Error()
		}
		return finish("Failed", reason)
	}
	t := p.Task
	opt := p.Options
	if s.Phase == "" {
		s.Phase = "Pending"
		s.PolicyUID = t.PolicyUID
		if vf, ok := x.(*api.Verification); ok {
			vf.Status.RulesDigest = p.RulesDigest
			vf.Status.RunnerProfile = p.RunnerProfile
		}
		s.BackupUID = t.BackupUID
		condition(&s.CommonStatus, 1, "Succeeded", "Unknown", "Pending")
		if r, ok := x.(*api.Restore); ok {
			r.Status.ResolvedBackup = p.Snapshot
			if p.Snapshot != nil && p.Snapshot.Verification != "True" {
				condition(&s.CommonStatus, 1, "WarningsPresent", "True", "UnverifiedBackup")
			}
		}
		return c.save(ctx, x)
	}
	if s.StartedAt == nil {
		s.StartedAt = &now
		s.Attempt = 1
	}
	if t.Operation == "verify" {
		t.VerificationStarted = s.StartedAt.Time
	} else if t.Started.IsZero() {
		t.Started = s.StartedAt.Time
	}
	def := time.Hour
	if t.Operation == "verify" {
		def = 30 * time.Minute
	}
	remaining := scheduler.Duration(opt.Timeout, def) - time.Since(s.StartedAt.Time)
	if remaining <= 0 {
		if t.Operation == "restore" && s.JobRef != "" {
			return finish("OutcomeUnknown", "OutcomeUnknown")
		}
		return finish("Failed", "DeadlineExceeded")
	}
	// Retry backoff consumes the same deadline as the attempts.
	if s.NextRetryAt != nil && now.Before(s.NextRetryAt) {
		return poll, nil
	}
	s.NextRetryAt = nil
	if t.Operation == "backup" && t.Major == "" {
		b := x.(*api.Backup)
		if b.Status.Engine == nil {
			t.Operation = "discover"
			t.S3 = api.S3{}
			remaining = min(remaining, 2*time.Minute)
		} else {
			t.Major = b.Status.Engine.MajorVersion
		}
	}
	name := fmt.Sprintf("%s-%s-%d", t.Operation, t.UID, s.Attempt)
	image := p.RunnerImage
	// An auto-detected major becomes known only after discovery.
	if image == "" || t.Major != p.Task.Major {
		image = c.image(t.Major)
	}
	out, e := c.jobWithImage(ctx, x, name, t, opt, remaining, image)
	if errors.Is(e, errBusy) {
		if s.JobRef == "" && metaReason(s.CommonStatus, "Scheduled") != "ConcurrencyLimitReached" {
			s.StartedAt = nil
			s.Attempt = 0
			condition(&s.CommonStatus, 1, "Scheduled", "False", "ConcurrencyLimitReached")
			return c.save(ctx, x)
		}
		return poll, nil
	}
	if e != nil {
		if e.Error() == "AccessDenied" || e.Error() == "TaskTooLarge" {
			return finish("Failed", e.Error())
		}
		return poll, e
	}
	if out == nil {
		if s.JobRef == name {
			return poll, nil
		}
		s.Phase = "Running"
		s.JobRef = name
		s.NextRetryAt = nil
		condition(&s.CommonStatus, 1, "Scheduled", "True", "JobCreated")
		return c.save(ctx, x)
	}
	s.Stage = out.Stage
	if r, ok := x.(*api.Restore); ok {
		r.Status.RestoreDuration = out.RestoreDuration
	}
	s.JobRef = name
	if t.Operation == "discover" && out.Success && out.Database != nil {
		x.(*api.Backup).Status.Engine = out.Database
		c.ttl(ctx, x, name, true)
		return c.save(ctx, x)
	}
	if !out.Success {
		if out.Reason == "OutcomeUnknown" {
			return finish("OutcomeUnknown", "OutcomeUnknown")
		}
		retries := api.Count(2)
		if opt.Retries != nil {
			retries = *opt.Retries
		}
		switch out.Reason {
		case "LockTimeout", "ConnectionFailed", "StorageUnavailable", "NetworkTimeout", "Evicted":
			if s.Attempt <= int32(retries) && t.Operation != "restore" {
				base := min(5*time.Minute, scheduler.Duration(opt.RetryDelay, 30*time.Second))
				d := min(5*time.Minute, base*(1<<min(s.Attempt-1, 12)))
				next := m.NewTime(now.Add(d))
				s.NextRetryAt = &next
				s.Phase = "Retrying"
				s.Attempt++
				c.ttl(ctx, x, name, false)
				return c.save(ctx, x)
			}
		}
	}
	switch o := x.(type) {
	case *api.Backup:
		o.Status.Artifact = out.Artifact
		o.Status.Engine = out.Database
		if out.Success && out.Artifact == nil {
			return finish("Failed", "ResultMissing")
		}
	case *api.Verification:
		o.Status.Artifact = out.Artifact
		o.Status.Statistics = out.Statistics
		o.Status.Results = out.Results
		o.Status.RestoreDuration = out.RestoreDuration
		o.Status.DownloadDuration = out.DownloadDuration
		o.Status.ChecksDuration = out.ChecksDuration
		o.Status.Truncated = out.Truncated
		if out.Artifact != nil {
			o.Status.Scope = out.Artifact.Scope
			o.Status.Checksum = "Skipped"
			if out.Reason == "ChecksumMismatch" {
				o.Status.Checksum = "Failed"
			} else if !out.ComputedOnly && out.Artifact.Checksum != nil && out.Stage != "Downloading" && out.Stage != "CollectingResult" {
				o.Status.Checksum = "Passed"
			}
		}
		if out.LastModified != nil {
			stamp := m.NewTime(*out.LastModified)
			o.Status.LastModified = &stamp
		}
		if a := out.Summary; a != nil {
			o.Status.Summary = &api.Summary{Total: int32(a.Total), Passed: int32(a.Passed), Warnings: int32(a.Warnings), Skipped: int32(a.Skipped), Failed: int32(a.Failed)}
			condition(&s.CommonStatus, 1, "WarningsPresent", fmt.Sprint(map[bool]string{true: "True", false: "False"}[a.Warnings > 0]), "ChecksCompleted")
		}
		if t.ManifestKey != "" && !t.ReadOnly && out.Artifact != nil {
			t.Operation = "publish"
			t.Publish = out
			pub, e := c.jobWithImage(ctx, x, "publish-"+t.UID, t, c.Config.Defaults["inspect"], min(remaining, 2*time.Minute), image)
			if e != nil || pub == nil {
				return poll, e
			}
			c.ttl(ctx, x, "publish-"+t.UID, pub.Success)
			if !pub.Success {
				return finish("Failed", "ReportPublicationFailed")
			}
		}
	}
	if !out.Success {
		return finish("Failed", out.Reason)
	}
	return finish("Succeeded", "Completed")
}

func (c *Controller) externalEngine(t *run.Task, f api.ExternalFormat, opts api.VerificationOptions) error {
	if f.Percona == nil {
		if f.Postgres == nil || (f.Format != "pg_dump_custom" && f.Format != "pg_dump_plain") {
			return errors.New("InvalidSource")
		}
		t.Major = string(f.Postgres.Version)
		return nil
	}
	physical := (f.Format == "xbstream" || f.Format == "xbcloud") && f.Compression == ""
	logical := f.Format == "mysqldump" && (f.Compression == "" || f.Compression == "gzip")
	if t.Operation != "verify" || f.Postgres != nil || f.Percona.Version != "8.0.36" || !(physical || logical) {
		return errors.New("InvalidSource")
	}
	if c.Config.Runners.Percona == "" {
		return errors.New("PerconaRunnerNotConfigured")
	}
	for _, rule := range opts.Checks {
		if rule.SQL == nil {
			return errors.New("UnsupportedCheck")
		}
	}
	t.Major = "percona"
	return nil
}

// PreviewRestore uses the same evidence and retention checks as reconciliation.
// It does not persist the plan or expose the task's credentials.
func PreviewRestore(ctx context.Context, c client.Client, r *api.Restore) (*api.Snapshot, error) {
	var p plan
	err := (&Controller{Client: c}).resolve(ctx, r, &p)
	return p.Snapshot, err
}
