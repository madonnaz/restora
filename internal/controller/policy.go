package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/madonnaz/restora/internal/observability"
	"github.com/madonnaz/restora/internal/readiness"
	core "k8s.io/api/core/v1"
	"sort"
	"strings"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/scheduler"
	ae "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const policyLabel = "restora.sh/policy-uid"

func metaReason(s api.CommonStatus, k string) string {
	if x := meta.FindStatusCondition(s.Conditions, k); x != nil {
		return x.Reason
	}
	return ""
}
func truth(b bool) string {
	if b {
		return "True"
	}
	return "False"
}
func attempt(o client.Object, s api.OperationStatus) *api.Attempt {
	return &api.Attempt{Name: o.GetName(), UID: string(o.GetUID()), Phase: s.Phase, Reason: metaReason(s.CommonStatus, "Succeeded"), CompletedAt: s.CompletedAt}
}
func (c *Controller) create(ctx context.Context, p *api.BackupPolicy, at time.Time, tag string, b *api.Backup) error {
	labels := map[string]string{policyLabel: string(p.UID)}
	if len(p.Name) <= 63 {
		labels["restora.sh/policy"] = p.Name
	}
	md := m.ObjectMeta{Namespace: p.Namespace, Name: tag + "-" + string(p.UID), Labels: labels}
	if !at.IsZero() {
		md.Name += fmt.Sprintf("-%d", at.Unix())
	}
	var obj client.Object
	if strings.HasPrefix(tag, "bk") {
		spec := api.BackupSpec{PolicyRef: api.Name(p.Name)}
		if !at.IsZero() {
			ts := m.NewTime(at)
			spec.ScheduledAt = &ts
		}
		obj = &api.Backup{ObjectMeta: md, Spec: spec}
	} else {
		v := &api.Verification{ObjectMeta: md, Spec: api.VerificationSpec{PolicyRef: api.Name(p.Name)}}
		if b != nil {
			labels["restora.sh/backup-uid"] = string(b.UID)
			v.Spec = api.VerificationSpec{BackupRef: api.Name(b.Name), VerificationOptions: p.Spec.Verification.VerificationOptions}
			if at.IsZero() {
				v.Name = "check-" + string(b.UID)
			}
		}
		obj = v
	}
	if e := c.Create(ctx, obj); ae.IsAlreadyExists(e) {
		if err := c.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
			return err
		}
		if obj.GetLabels()[policyLabel] != string(p.UID) {
			return fmt.Errorf("operation name collision")
		}
	} else if e != nil {
		return e
	}
	return nil
}
func (c *Controller) policy(ctx context.Context, p *api.BackupPolicy) (ctrl.Result, error) {
	old := p.DeepCopy()
	s := &p.Status
	set := func(kind, val, reason string) { condition(&s.CommonStatus, p.Generation, kind, val, reason) }
	save := func() (ctrl.Result, error) {
		for i, cond := range s.Conditions {
			if prev := meta.FindStatusCondition(old.Status.Conditions, cond.Type); prev != nil && prev.Status == cond.Status && (cond.Reason != "MissedDeadline" || prev.Reason == cond.Reason) {
				s.Conditions[i].LastTransitionTime = prev.LastTransitionTime
			}
		}
		if !equal(old.Status, p.Status) {
			result, err := c.save(ctx, p)
			if err == nil {
				observability.Observe(p)
			}
			return result, err
		}
		observability.Observe(p)
		return poll, nil
	}
	first := meta.FindStatusCondition(old.Status.Conditions, "BackupHealthy") == nil
	spec := p.Spec
	uid := string(p.UID)
	enabled := spec.Verification != nil && spec.Verification.Enabled
	external := spec.Source.ExistingBackups != nil
	set("Suspended", truth(spec.Suspend), map[bool]string{true: "Suspended", false: "Active"}[spec.Suspend])
	set("StorageReady", "True", "Configured")
	var st api.BackupStorage
	if spec.Storage.Ref != "" {
		if e := c.direct().Get(ctx, key(p, string(spec.Storage.Ref)), &st); e != nil || st.DeletionTimestamp != nil {
			if e != nil && !ae.IsNotFound(e) {
				return poll, e
			}
			s.LastVerifiedBackup = nil
			set("StorageReady", "False", "StorageNotFound")
			set("Ready", "False", "StorageNotFound")
			if spec.Suspend {
				set("Ready", "Unknown", "Suspended")
			}
			return save()
		}
		if !external && st.Spec.AccessMode == "ReadOnly" {
			s.LastVerifiedBackup = nil
			set("StorageReady", "False", "ReadOnlyStorage")
			set("Ready", "False", "ReadOnlyStorage")
			if spec.Suspend {
				set("Ready", "Unknown", "Suspended")
			}
			return save()
		}
		if r := meta.FindStatusCondition(st.Status.Conditions, "Ready"); r != nil && r.ObservedGeneration == st.Generation && st.Status.ObservedGeneration == st.Generation {
			set("StorageReady", string(r.Status), r.Reason)
		} else {
			set("StorageReady", "Unknown", "StoragePending")
		}
	}
	var bl api.BackupList
	var vl api.VerificationList
	if e := c.List(ctx, &bl, client.InNamespace(p.Namespace)); e != nil {
		return poll, e
	}
	if e := c.List(ctx, &vl, client.InNamespace(p.Namespace)); e != nil {
		return poll, e
	}
	var bs []api.Backup
	var vs []api.Verification
	for _, b := range bl.Items {
		if b.Status.PolicyUID == uid || b.Status.PolicyUID == "" && b.Labels[policyLabel] == uid {
			bs = append(bs, b)
		}
	}
	for _, v := range vl.Items {
		if v.Status.PolicyUID == uid || v.Status.PolicyUID == "" && v.Labels[policyLabel] == uid {
			vs = append(vs, v)
		}
	}
	sort.Slice(bs, func(i, j int) bool { return bs[j].CreationTimestamp.Before(&bs[i].CreationTimestamp) })
	sort.Slice(vs, func(i, j int) bool { return vs[j].CreationTimestamp.Before(&vs[i].CreationTimestamp) })

	busyB, busyV := false, false
	if len(bs) > 0 {
		s.LastBackupAttempt = attempt(&bs[0], bs[0].Status.OperationStatus)
	}
	if len(vs) > 0 {
		s.LastVerificationAttempt = attempt(&vs[0], vs[0].Status.OperationStatus)
	}
	set("BackupHealthy", "Unknown", "Pending")
	set("VerificationHealthy", "Unknown", "Pending")
	set("WarningsPresent", "False", "NoWarnings")
	set("BackupFresh", "Unknown", "Disabled")
	if spec.Retention == nil || spec.Retention.Enabled == nil || !*spec.Retention.Enabled {
		set("RetentionHealthy", "Unknown", "Disabled")
	}
	// Attempts are ordered by request time, outcomes by completion time,
	// and available copies by the snapshot timestamp.
	OrderResults(vs)
	latest := completedChecks(vs, uid)
	haveV := false
	var lastCheck *api.Verification
	for i := range vs {
		v := &vs[i]
		if !done(v.Status.Phase) {
			busyV = true
			continue
		}

		if !haveV {
			haveV = true
			lastCheck = v
			set("VerificationHealthy", truth(v.Status.Phase == "Succeeded"), v.Status.Phase)
			if v.Status.Summary != nil && v.Status.Summary.Warnings > 0 {
				set("WarningsPresent", "True", "CheckWarnings")
			}

		}
	}
	if !enabled {
		set("VerificationHealthy", "Unknown", "Disabled")
	}
	digest := RulesDigest(p, &st)
	if lastCheck != nil && lastCheck.Status.Phase == "Succeeded" && lastCheck.Status.RulesDigest != digest && enabled {
		set("VerificationHealthy", "False", "ChecksChanged")
	}
	s.LastVerifiedBackup = nil
	if external {
		s.LastModified = nil
		s.AgeSource = ""
		if lastCheck != nil && lastCheck.Status.LastModified != nil {
			s.LastModified = lastCheck.Status.LastModified
			s.AgeSource = "LastModified"
		}
		set("BackupHealthy", "Unknown", "NotApplicable")
		if spec.Source.ExistingBackups.MaxAge != "" && s.LastModified == nil {
			set("BackupFresh", "Unknown", "Pending")
		}
		if s.LastModified != nil && spec.Source.ExistingBackups.MaxAge != "" {
			age := time.Since(s.LastModified.Time)
			fresh := age >= 0 && age <= scheduler.Duration(spec.Source.ExistingBackups.MaxAge, 0)
			set("BackupFresh", truth(fresh), map[bool]string{true: "Fresh", false: "BackupTooOld"}[fresh])
		}
		s.LastVerifiedBackup = externalSnapshot(vs, uid, digest)
	} else {
		s.LastModified = nil
		s.AgeSource = ""
	}
	sort.Slice(bs, func(i, j int) bool { return newerBackup(&bs[i], &bs[j]) })
	var newest, lastCompleted *api.Backup
	haveB := false
	for i := range bs {
		b := &bs[i]
		if !done(b.Status.Phase) {
			busyB = true
			continue
		}
		if lastCompleted == nil || newerResult(b.Status.OperationStatus, lastCompleted.Status.OperationStatus, b.ObjectMeta, lastCompleted.ObjectMeta) {
			lastCompleted = b
			haveB = true
			set("BackupHealthy", truth(b.Status.Phase == "Succeeded"), b.Status.Phase)
		}
		if b.DeletionTimestamp != nil || unavailable(b) || b.Status.Phase != "Succeeded" || b.Status.Artifact == nil {
			continue
		}
		if newest == nil {
			newest = b
			s.Source = b.Status.Engine
		}
		prev := b.Status.Verification
		v := latest[string(b.UID)]
		if v != nil {
			b.Status.Verification = &api.BackupVerification{Phase: v.Status.Phase, Ref: v.Name}
			if v.Status.Phase == "Succeeded" && !matchesVerification(b, v) {
				b.Status.Verification.Phase = "Failed"
				if enabled {
					set("VerificationHealthy", "False", "ArtifactChanged")
				}
			}
			if b.Status.Verification.Phase == "Succeeded" && currentEvidence(v, digest) && s.LastVerifiedBackup == nil {
				s.LastVerifiedBackup = snapshot(b)
				s.LastVerifiedBackup.VerifiedAt = v.Status.CompletedAt
				s.LastVerifiedBackup.Checks = v.Status.Summary
				s.LastVerifiedBackup.RestoreDuration = v.Status.RestoreDuration
			}
		} else if prev != nil && prev.Phase == "Succeeded" {
			// A deleted check must not authorize recovery or release an older protected backup.
			b.Status.Verification = &api.BackupVerification{Phase: "Failed", Ref: prev.Ref}
			if enabled {
				set("VerificationHealthy", "False", "VerificationMissing")
			}
		} else if enabled && (!spec.Suspend || b.Annotations["restora.sh/verify-now"] == "true") && (prev == nil || prev.Phase == "Pending" && prev.Ref == "") {
			b.Status.Verification = &api.BackupVerification{Phase: "Pending"}
			if spec.Verification.Schedule.Schedule == "" || b.Annotations["restora.sh/verify-now"] == "true" || spec.Verification.RunOnCreate && len(vs) == 0 && b == newest {
				if e := c.create(ctx, p, time.Time{}, "check", b); e != nil {
					return poll, e
				}
				b.Status.Verification.Ref = "check-" + string(b.UID)
			}
		}
		if !equal(prev, b.Status.Verification) {
			if e := c.Status().Update(ctx, b); e != nil {
				return poll, e
			}
		}
	}
	s.LastSuccessfulBackup = nil
	if newest != nil {
		s.LastSuccessfulBackup = snapshot(newest)
	}
	now := time.Now().UTC()
	set("ObjectivesMet", "Unknown", "Disabled")
	set("AnomalyDetected", "Unknown", "Disabled")
	if enabled {
		settings := spec.Verification
		if settings.Objectives != nil {
			selected := VerifiedRun(vs, s.LastVerifiedBackup, uid, digest)
			reasons := readiness.Objectives(now, settings.Objectives, s.LastVerifiedBackup, selected)
			if len(reasons) > 0 {
				set("ObjectivesMet", "False", reasons[0])
			} else {
				set("ObjectivesMet", "True", "WithinLimits")
			}
		}
		if settings.Anomalies != nil && settings.Anomalies.Enabled && lastCheck != nil && lastCheck.Status.RulesDigest == digest {
			if alerts := readiness.Anomalies(vs); len(alerts) > 0 {
				set("AnomalyDetected", "True", alerts[0])
				set("WarningsPresent", "True", alerts[0])
			} else {
				set("AnomalyDetected", "False", "NoAlert")
			}
		}
	}
	for _, verify := range []bool{false, true} {
		var cfg api.Schedule
		cursor, tag, busy := &s.NextBackupTime, "bk", busyB
		if verify {
			cursor, tag, busy = &s.NextVerificationTime, "vf", busyV
			if enabled {
				cfg = spec.Verification.Schedule
			}
		} else if spec.Backup != nil {
			cfg = spec.Backup.Schedule
		}
		health := "BackupHealthy"
		var completed *m.Time
		if verify {
			health = "VerificationHealthy"
			if lastCheck != nil {
				completed = lastCheck.Status.CompletedAt
			}
		} else if lastCompleted != nil {
			completed = lastCompleted.Status.CompletedAt
		}
		// A missed deadline stays unhealthy until a later result or a schedule change.
		if prev := meta.FindStatusCondition(old.Status.Conditions, health); prev != nil && prev.Reason == "MissedDeadline" && prev.ObservedGeneration == p.Generation && (completed == nil || !completed.After(prev.LastTransitionTime.Time)) {
			set(health, "False", "MissedDeadline")
		}
		if spec.Suspend {
			*cursor = nil
			continue
		}
		if first && cfg.RunOnCreate && (!verify || external) {
			if e := c.create(ctx, p, time.Time{}, tag, nil); e != nil {
				return poll, e
			}
		}
		if cfg.Schedule == "" {
			*cursor = nil
			continue
		}
		since := now
		if *cursor != nil && old.Status.ObservedGeneration == p.Generation {
			since = (*cursor).Time.Add(-time.Second)
		}
		slot, e := scheduler.Compute(cfg, string(spec.TimeZone), since, now)
		if e != nil {
			set("Ready", "False", "InvalidSchedule")
			return save()
		}
		if !slot.Due.IsZero() {
			if slot.Missed {
				set(health, "False", "MissedDeadline")
				if c.recorder != nil {
					c.recorder.Eventf(p, nil, "Warning", "MissedDeadline", "ScheduleSkipped", "Skipped %s at %s", tag, slot.Due.UTC())
				}
			} else if !busy {
				var b *api.Backup
				if verify {
					b = newest
				}
				if !verify || external || b != nil {
					if verify && b != nil && spec.Verification.SkipAlreadyVerified && b.Status.Verification != nil && b.Status.Verification.Phase == "Succeeded" {
						// Only skip when the configuration of the previous verification is identical.
						v := latest[string(b.UID)]
						limits := spec.Verification.Objectives
						needsRecheck := limits != nil && limits.MaxVerificationAge != "" && (v == nil || v.Status.CompletedAt.IsZero() || slot.Next.Sub(v.Status.CompletedAt.Time) > scheduler.Duration(limits.MaxVerificationAge, 0))
						if currentEvidence(v, digest) && !needsRecheck && !timeDependent(spec.Verification.Checks) && c.sameVerification(ctx, v, b, p) {
							*cursor = &m.Time{Time: slot.Next}
							continue
						}
					}
					if e := c.create(ctx, p, slot.Due, tag, b); e != nil {
						return poll, e
					}
				}
			}
		}
		*cursor = &m.Time{Time: slot.Next}
	}
	if err := c.cleanup(ctx, p, bs, vs, digest, meta.IsStatusConditionFalse(s.Conditions, "VerificationHealthy")); err != nil {
		return poll, err
	}
	val, reason := "True", "Healthy"
	if condition := meta.FindStatusCondition(s.Conditions, "StorageReady"); condition != nil && condition.Status == m.ConditionUnknown {
		val, reason = "Unknown", condition.Reason
	}
	if !external && (!haveB || newest == nil) || enabled && (!haveV || s.LastVerifiedBackup == nil) || external && spec.Source.ExistingBackups.MaxAge != "" && s.LastModified == nil {
		val, reason = "Unknown", "Pending"
	}
	for _, k := range []string{"ObjectivesMet", "RetentionHealthy", "BackupFresh", "VerificationHealthy", "BackupHealthy", "StorageReady"} {
		if meta.IsStatusConditionFalse(s.Conditions, k) {
			val, reason = "False", metaReason(s.CommonStatus, k)
		}
	}
	if spec.Suspend {
		val, reason = "Unknown", "Suspended"
	}
	if !spec.Suspend {
		if err := c.history(ctx, p, bs, vs); err != nil {
			return poll, err
		}
	}
	set("Ready", val, reason)
	return save()
}
func timeDependent(checks []api.Check) bool {
	for _, ch := range checks {
		if ch.DataFreshness != nil && ch.DataFreshness.RelativeTo == "VerificationTime" {
			return true
		}
	}
	return false
}

// A missing or ambiguous previous plan forces another verification.
func (c *Controller) sameVerification(ctx context.Context, v *api.Verification, b *api.Backup, pol *api.BackupPolicy) bool {
	var cm core.ConfigMap
	if c.Get(ctx, key(v, "plan-"+string(v.UID)), &cm) != nil || !m.IsControlledBy(&cm, v) {
		return false
	}
	var prev, next plan
	if json.Unmarshal([]byte(cm.Data["plan"]), &prev) != nil || prev.Task.UID != string(v.UID) || prev.Task.BackupUID != string(b.UID) {
		return false
	}
	candidate := v.DeepCopy()
	candidate.Spec = api.VerificationSpec{BackupRef: api.Name(b.Name), VerificationOptions: pol.Spec.Verification.VerificationOptions}
	if c.resolve(ctx, candidate, &next) != nil {
		return false
	}
	if c.selectImage(&next) != nil {
		return false
	}
	return equal(prev, next)
}
