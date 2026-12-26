package controller

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/retention"
	"github.com/madonnaz/restora/internal/run"
	"github.com/madonnaz/restora/pkg/storage/s3"
	batch "k8s.io/api/batch/v1"
	ae "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Selection and reservation share a critical section in the elected manager.
// Reservations survive restarts. An ambiguous deletion stays quarantined.
var selectionMu sync.Mutex

func unavailable(b *api.Backup) bool {
	switch b.Status.Stage {
	case "Pruning", "Pruned", "PruneFailed":
		return true
	}
	return false
}

func cleanupRun(p *api.BackupPolicy, bs []api.Backup, vs []api.Verification) string {
	var latest time.Time
	var id string
	consider := func(uid string, s api.OperationStatus) {
		if s.PolicyUID != string(p.UID) || s.Phase != "Succeeded" || s.CompletedAt == nil {
			return
		}
		if t := s.CompletedAt.Time; t.After(latest) || t.Equal(latest) && uid > id {
			latest, id = t, uid
		}
	}
	for i := range bs {
		consider(string(bs[i].UID), bs[i].Status.OperationStatus)
	}
	for i := range vs {
		consider(string(vs[i].UID), vs[i].Status.OperationStatus)
	}
	hash := sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%s", p.UID, p.Generation, id)))
	return fmt.Sprintf("prune-%x", hash[:16])
}

func (c *Controller) protected(ctx context.Context, p *api.BackupPolicy) (map[string]bool, error) {
	var rs api.RestoreList
	var vs api.VerificationList
	ns := client.InNamespace(p.Namespace)
	if err := c.direct().List(ctx, &rs, ns); err != nil {
		return nil, err
	}
	if err := c.direct().List(ctx, &vs, ns); err != nil {
		return nil, err
	}
	active := map[string]bool{}
	mark := func(s api.OperationStatus, ref, policy api.Name, external bool) {
		if s.Phase == "Succeeded" || s.Phase == "Failed" {
			return
		}
		if s.BackupUID != "" {
			active[s.BackupUID] = true
		} else if ref != "" {
			active[string(ref)] = true
		} else if external || string(policy) == p.Name {
			active["*"] = true
		}
	}
	for _, r := range rs.Items {
		mark(r.Status.OperationStatus, r.Spec.BackupRef, r.Spec.PolicyRef, r.Spec.Artifact != nil)
	}
	for _, v := range vs.Items {
		mark(v.Status.OperationStatus, v.Spec.BackupRef, v.Spec.PolicyRef, v.Spec.Artifact != nil)
	}
	return active, nil
}

func markPrune(b *api.Backup, stage, job string) {
	b.Status.Stage = stage
	meta.SetStatusCondition(&b.Status.Conditions, m.Condition{Type: "Pruned", Reason: stage, Message: job, ObservedGeneration: b.Generation, Status: map[string]m.ConditionStatus{"Pruning": m.ConditionUnknown, "Pruned": m.ConditionTrue, "PruneFailed": m.ConditionFalse}[stage]})
}

func (c *Controller) cleanup(ctx context.Context, p *api.BackupPolicy, bs []api.Backup, vs []api.Verification, digest string, failed bool) error {
	selectionMu.Lock()
	defer selectionMu.Unlock()
	r := p.Spec.Retention
	disabled := r == nil || r.Enabled == nil || !*r.Enabled || p.Spec.Source.ExistingBackups != nil
	set := func(value, reason string) {
		condition(&p.Status.CommonStatus, p.Generation, "RetentionHealthy", value, reason)
	}
	uid := string(p.UID)
	t := run.Task{Operation: "prune", PolicyUID: uid, Policy: p.Name}
	job := cleanupRun(p, bs, vs)
	// Only observe an already reserved batch. Never retry by selecting substitutes.
	var pending []*api.Backup
	var existing string
	for i := range bs {
		b := &bs[i]
		if b.Status.PolicyUID != uid || b.Status.Stage != "Pruning" {
			continue
		}
		cond := meta.FindStatusCondition(b.Status.Conditions, "Pruned")
		if cond == nil || !strings.HasPrefix(cond.Message, "prune-") || existing != "" && existing != cond.Message {
			set("False", "RetentionFailed")
			return nil
		}
		existing = cond.Message
		pending = append(pending, b)
	}
	if len(pending) > 0 {
		var j batch.Job
		err := c.direct().Get(ctx, key(p, existing), &j)
		if err != nil && !ae.IsNotFound(err) {
			return err
		}
		success := false
		if err == nil {
			if !m.IsControlledBy(&j, p) {
				set("False", "RetentionFailed")
				return nil
			}
			cancel := disabled || p.Spec.Suspend || r.DryRun == nil || *r.DryRun || p.Status.Retention == nil || p.Status.Retention.ObservedGeneration != p.Generation || failed && (r.SuspendOnVerificationFailure == nil || *r.SuspendOnVerificationFailure)
			for _, b := range pending {
				until := b.Annotations["restora.sh/pinned-until"]
				ts, err := time.Parse(time.RFC3339, until)
				cancel = cancel || b.Annotations["restora.sh/pinned"] == "true" || until != "" && (err != nil || time.Now().Before(ts))
			}
			if cancel {
				if j.Status.Succeeded == 0 && j.Status.Failed == 0 {
					return client.IgnoreNotFound(c.Delete(ctx, &j, client.PropagationPolicy(m.DeletePropagationForeground)))
				}
			}
			out, err := c.job(ctx, p, existing, t, c.Config.Defaults["prune"], 10*time.Minute)
			if err != nil {
				return err
			}
			if out == nil {
				set("Unknown", "Pruning")
				return nil
			}
			success = out.Success
		}
		stage := "PruneFailed"
		if success {
			stage = "Pruned"
		}
		for _, b := range pending {
			markPrune(b, stage, existing)
			if err := c.Status().Update(ctx, b); err != nil {
				return err
			}
		}
		c.ttl(ctx, p, existing, success)
		if success {
			set("True", retentionReason(p.Status.Retention))
		} else {
			set("False", "RetentionFailed")
		}
		return nil
	}
	if disabled || p.Spec.Suspend {
		if disabled {
			p.Status.Retention = nil
		}
		meta.RemoveStatusCondition(&p.Status.Conditions, "RetentionHealthy")
		return nil
	}
	// A durable run identifier prevents a replay from resetting maxDeletesPerRun.
	for i := range bs {
		b := &bs[i]
		if cond := meta.FindStatusCondition(b.Status.Conditions, "Pruned"); cond != nil && cond.Message == job && b.Status.PolicyUID == uid {
			if b.Status.Stage == "PruneFailed" {
				set("False", "RetentionFailed")
				return nil
			}
			if b.Status.Stage == "Pruned" {
				set("True", retentionReason(p.Status.Retention))
				return nil
			}
		}
	}
	active, err := c.protected(ctx, p)
	if err != nil {
		return err
	}
	loc, err := time.LoadLocation(string(p.Spec.TimeZone))
	if err != nil {
		set("False", "InvalidTimeZone")
		return nil
	}
	enabled := p.Spec.Verification != nil && p.Spec.Verification.Enabled
	latest := completedChecks(vs, uid)
	var copies []retention.Copy
	byUID := map[string]*api.Backup{}
	for i := range bs {
		b := &bs[i]
		s := b.Status
		if s.PolicyUID != uid || s.Phase != "Succeeded" || unavailable(b) {
			continue
		}
		a := s.Artifact
		if a == nil || a.Checksum == nil || a.ManifestURI == "" || s.StartedAt == nil || s.CompletedAt == nil || b.DeletionTimestamp != nil {
			set("False", "RetentionFailed")
			return nil
		}
		id := string(b.UID)
		byUID[id] = b
		v := s.Verification
		waiting := enabled && (v == nil || !done(v.Phase)) && (p.Spec.Verification.Schedule.Schedule == "" || v != nil && v.Ref != "")
		current := matchesVerification(b, latest[id]) && currentEvidence(latest[id], digest)
		copies = append(copies, retention.Copy{UID: id, Current: current, Created: s.StartedAt.Time, Bytes: a.SizeBytes, Verified: v != nil && v.Phase == "Succeeded", Active: waiting || active["*"] || active[id] || active[b.Name], Pinned: b.Annotations["restora.sh/pinned"] == "true", PinnedUntil: b.Annotations["restora.sh/pinned-until"]})
	}
	now := time.Now().UTC().Truncate(time.Second)
	plan, err := retention.Build(*r, copies, now, loc, enabled && failed)
	if err != nil {
		set("False", "RetentionFailed")
		return nil
	}
	plan.Status.ObservedGeneration = p.Generation
	if prev := p.Status.Retention; prev != nil {
		plan.Status.CalculatedAt = prev.CalculatedAt
		if !equal(*prev, plan.Status) {
			plan.Status.CalculatedAt = m.NewTime(now)
		}
	}
	p.Status.Retention = &plan.Status
	if len(plan.Delete) == 0 {
		set("True", retentionReason(p.Status.Retention))
		return nil
	}
	// Policy reconciliation took its snapshot before acquiring selectionMu.
	// If an operation completed in between, defer deletion until the policy
	// reflects the latest outcome, especially a failed verification.
	current, err := c.retentionSnapshotCurrent(ctx, p, bs, vs)
	if err != nil {
		return err
	}
	if !current {
		set("Unknown", "PlanChanged")
		return nil
	}
	if storage, err := c.bind(ctx, p, p.Spec.Storage, p.Name, &t); err != nil || t.ReadOnly || digest == "" || RulesDigest(p, storage) != digest {
		set("False", "RetentionFailed")
		return nil
	}
	t.UID = job
	t.Prune = &run.Prune{Limit: 10}
	if r.MaxDeletesPerRun != nil {
		t.Prune.Limit = *r.MaxDeletesPerRun
	}
	prefix := strings.TrimSuffix(t.Prefix, "/") + "/"
	// Revalidate the surviving newest and verified copies against S3 too.
	// A lifecycle rule may already have expired them behind the controller.
	var keep []string
	for id, reasons := range plan.Reasons {
		if slices.Contains(reasons, "latest") || slices.Contains(reasons, "keepLastVerified") {
			keep = append(keep, id)
		}
	}
	slices.Sort(keep)
	for i, id := range append(plan.Delete, keep...) {
		b := byUID[id]
		a := b.Status.Artifact
		bucket, path, err := s3.ParseURI(a.ManifestURI)
		k := b.Status.StartedAt.UTC().Format("2006/01/02/") + id + "/manifest.json"
		if err != nil || bucket != string(t.S3.Bucket) || path != prefix+k || a.URI != strings.TrimSuffix(a.ManifestURI, "manifest.json")+"backup.dump" {
			set("False", "RetentionFailed")
			return nil
		}
		x := run.PruneCopy{UID: id, ManifestKey: k, SHA256: a.Checksum.Value, Size: a.SizeBytes, VersionID: a.VersionID, Verified: b.Status.Verification != nil && b.Status.Verification.Phase == "Succeeded"}
		if i < len(plan.Delete) {
			t.Prune.Copies = append(t.Prune.Copies, x)
		} else {
			t.Prune.Keep = append(t.Prune.Keep, x)
		}
	}
	// Status writes are optimistic locks on the exact versions used for planning,
	// including the pin annotations. A conflict aborts before starting a Job.
	stages := map[string]string{}
	for _, id := range plan.Delete {
		b := byUID[id]
		stages[id] = b.Status.Stage
		markPrune(b, "Pruning", job)
		if err := c.Status().Update(ctx, b); err != nil {
			return err
		}
	}
	var fresh api.BackupPolicy
	if err := c.direct().Get(ctx, client.ObjectKeyFromObject(p), &fresh); err != nil {
		return err
	}
	if fresh.UID != p.UID || fresh.Generation != p.Generation || fresh.DeletionTimestamp != nil {
		return nil
	}
	_, err = c.job(ctx, p, job, t, c.Config.Defaults["prune"], 10*time.Minute)
	if errors.Is(err, errBusy) {
		for _, id := range plan.Delete {
			b := byUID[id]
			b.Status.Stage = stages[id]
			meta.RemoveStatusCondition(&b.Status.Conditions, "Pruned")
			if e := c.Status().Update(ctx, b); e != nil {
				return e
			}
		}
		set("Unknown", "ConcurrencyLimitReached")
		return nil
	}
	if err != nil {
		return err
	}
	set("Unknown", "Pruning")
	return nil
}

func retentionReason(s *api.RetentionStatus) string {
	if s != nil && s.PlannedDeletes > 0 && s.DeletionCandidates > s.PlannedDeletes {
		return "RetentionLimitReached"
	}
	if s != nil && s.DryRun {
		return "DryRun"
	}
	return "RetentionSucceeded"
}

func (c *Controller) retentionSnapshotCurrent(ctx context.Context, p *api.BackupPolicy, bs []api.Backup, vs []api.Verification) (bool, error) {
	uid := string(p.UID)
	pending := map[string]string{}
	for i := range bs {
		if bs[i].Status.PolicyUID == uid {
			pending[string(bs[i].UID)] = bs[i].ResourceVersion
		}
	}
	for i := range vs {
		if vs[i].Status.PolicyUID == uid {
			pending[string(vs[i].UID)] = vs[i].ResourceVersion
		}
	}
	ns := client.InNamespace(p.Namespace)
	var backups api.BackupList
	var checks api.VerificationList
	if err := c.direct().List(ctx, &backups, ns); err != nil {
		return false, err
	}
	if err := c.direct().List(ctx, &checks, ns); err != nil {
		return false, err
	}
	matches := func(o client.Object) bool {
		id := string(o.GetUID())
		rv, ok := pending[id]
		delete(pending, id)
		return ok && rv == o.GetResourceVersion()
	}
	for i := range backups.Items {
		b := &backups.Items[i]
		if b.Status.PolicyUID == uid && !matches(b) {
			return false, nil
		}
	}
	for i := range checks.Items {
		v := &checks.Items[i]
		if v.Status.PolicyUID == uid && !matches(v) {
			return false, nil
		}
	}
	return len(pending) == 0, nil
}
