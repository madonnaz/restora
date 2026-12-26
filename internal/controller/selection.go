package controller

import (
	"sort"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Kubernetes timestamps are second-granularity. Prefer a failure over a
// success when completions are tied and the ordering cannot be established.
func newerResult(a, b api.OperationStatus, am, bm m.ObjectMeta) bool {
	at, bt := am.CreationTimestamp, bm.CreationTimestamp
	if a.CompletedAt != nil {
		at = *a.CompletedAt
	}
	if b.CompletedAt != nil {
		bt = *b.CompletedAt
	}
	if !at.Equal(&bt) {
		return at.After(bt.Time)
	}
	if (a.Phase == "Failed") != (b.Phase == "Failed") {
		return a.Phase == "Failed"
	}
	return am.UID > bm.UID
}

func newerBackup(a, b *api.Backup) bool {
	if b == nil {
		return true
	}
	when := func(x *api.Backup) time.Time {
		if x.Status.StartedAt != nil {
			return x.Status.StartedAt.Time
		}
		return x.CreationTimestamp.Time
	}
	at, bt := when(a), when(b)
	return at.After(bt) || at.Equal(bt) && a.UID > b.UID
}

// A backup's denormalized status can lag behind a failed recheck. Read the
// verification records directly when resolving LatestVerified.
func completedChecks(items []api.Verification, policy string) map[string]*api.Verification {
	latest := map[string]*api.Verification{}
	for i := range items {
		v := &items[i]
		if v.Status.PolicyUID != policy || !done(v.Status.Phase) {
			continue
		}
		id := v.Status.BackupUID
		if prev := latest[id]; prev == nil || newerResult(v.Status.OperationStatus, prev.Status.OperationStatus, v.ObjectMeta, prev.ObjectMeta) {
			latest[id] = v
		}
	}
	return latest
}

func matchesVerification(b *api.Backup, v *api.Verification) bool {
	if v == nil || v.Status.Phase != "Succeeded" || v.Status.BackupUID != string(b.UID) || v.Status.PolicyUID != b.Status.PolicyUID {
		return false
	}
	return b.Status.Artifact.MatchesManagedCopy(v.Status.Artifact)
}

// Retention can still protect historical passes. Only complete current
// evidence permits automatic recovery.
func currentEvidence(v *api.Verification, digest string) bool {
	if v == nil || v.DeletionTimestamp != nil || digest == "" {
		return false
	}
	s := v.Status
	a := s.Summary
	return s.Phase == "Succeeded" && !s.CompletedAt.IsZero() && s.RulesDigest == digest && s.Checksum != "Failed" && a != nil && a.Failed == 0 && a.Skipped == 0 && a.Passed >= 0 && a.Warnings >= 0 && a.Total <= 1024 && int64(a.Passed)+int64(a.Warnings) == int64(a.Total)
}

// Input is sorted by completion, newest first. Only the latest result per
// object is authoritative. An unversioned key denotes its current content.
func externalSnapshot(vs []api.Verification, uid, digest string) *api.Snapshot {
	seen := map[[2]string]bool{}
	var best *api.Verification
	for i := range vs {
		v := &vs[i]
		s := v.Status
		if s.PolicyUID != uid || s.BackupUID != "" || !done(s.Phase) || s.Artifact == nil {
			continue
		}
		key := [2]string{s.Artifact.URI, s.Artifact.VersionID}
		if seen[key] {
			continue
		}
		seen[key] = true
		if !currentEvidence(v, digest) || s.LastModified.IsZero() || s.Artifact.URI == "" {
			continue
		}
		if best == nil || best.Status.LastModified.Before(s.LastModified) {
			best = v
		}
	}
	if best == nil {
		return nil
	}
	s := best.Status
	return &api.Snapshot{Artifact: s.Artifact, VerifiedAt: s.CompletedAt, Checks: s.Summary, RestoreDuration: s.RestoreDuration, SizeBytes: s.Artifact.SizeBytes, Scope: s.Artifact.Scope, Verification: "True"}
}

// VerifiedRun links the selected copy to its actual verification, which
// can differ from the latest attempt when a newer backup failed.
func VerifiedRun(vs []api.Verification, b *api.Snapshot, uid, digest string) *api.Verification {
	if b == nil || b.Artifact == nil {
		return nil
	}
	for i := range vs {
		v := &vs[i]
		s := v.Status
		if s.PolicyUID != uid || s.BackupUID != b.UID || !done(s.Phase) {
			continue
		}
		if s.Artifact == nil {
			if b.UID != "" {
				return nil
			}
			continue
		}
		if b.UID == "" && (s.Artifact.URI != b.Artifact.URI || s.Artifact.VersionID != b.Artifact.VersionID) {
			continue
		}
		if !currentEvidence(v, digest) || b.UID == "" && !equal(s.Artifact, b.Artifact) || b.UID != "" && !s.Artifact.MatchesManagedCopy(b.Artifact) {
			return nil
		}
		return v
	}
	return nil
}

// OrderResults applies the same failure-first tie break to CLI and controller.
func OrderResults(vs []api.Verification) {
	sort.Slice(vs, func(i, j int) bool {
		return newerResult(vs[i].Status.OperationStatus, vs[j].Status.OperationStatus, vs[i].ObjectMeta, vs[j].ObjectMeta)
	})
}
