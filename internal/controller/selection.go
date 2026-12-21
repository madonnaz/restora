package controller

import (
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
	a, r := b.Status.Artifact, v.Status.Artifact
	return a != nil && r != nil && a.URI != "" && a.URI == r.URI && a.VersionID == r.VersionID && a.Checksum != nil && r.Checksum != nil && a.Checksum.Value != "" && *a.Checksum == *r.Checksum
}

// Input is sorted by completion, newest first. Only the latest result per
// object is authoritative. An unversioned key denotes its current content.
func externalSnapshot(vs []api.Verification, uid string) *api.Snapshot {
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
		if s.Phase != "Succeeded" || s.LastModified == nil {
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
