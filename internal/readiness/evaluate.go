// Package readiness evaluates recorded evidence without contacting storage.
package readiness

import (
	"sort"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Objectives distinguishes the database snapshot from S3 upload time.
func Objectives(now time.Time, limits *api.RecoveryObjectives, copy *api.Snapshot, v *api.Verification) []string {
	if limits == nil {
		return nil
	}
	if copy == nil || v == nil {
		return []string{"NoVerifiedBackup"}
	}
	var reasons []string
	check := func(limit api.Duration, value time.Duration, known bool, unknown, exceeded string) {
		if limit == "" {
			return
		}
		d, err := time.ParseDuration(string(limit))
		switch {
		case err != nil || d <= 0:
			reasons = append(reasons, "InvalidObjective")
		case !known || value < 0:
			reasons = append(reasons, unknown)
		case value > d:
			reasons = append(reasons, exceeded)
		}
	}
	age := func(stamp *metav1.Time) time.Duration {
		if stamp.IsZero() {
			return -1
		}
		return now.Sub(stamp.Time)
	}
	s := v.Status
	check(limits.MaxBackupAge, age(copy.CreatedAt), true, "UnknownSnapshotTime", "BackupTooOld")
	check(limits.MaxVerificationAge, age(s.CompletedAt), true, "UnknownVerificationTime", "VerificationExpired")
	restore, err := time.ParseDuration(s.RestoreDuration)
	check(limits.MaxRestoreDuration, restore, err == nil, "UnknownRestoreDuration", "RestoreTooSlow")
	check(limits.MaxVerificationDuration, age(s.StartedAt)-age(s.CompletedAt), !s.StartedAt.IsZero() && !s.CompletedAt.IsZero(), "UnknownVerificationDuration", "VerificationTooSlow")
	return reasons
}

// Anomalies compares distinct, comparable artifacts. Input is newest first.
// A failed recheck supersedes an earlier pass, even for an unversioned key.
func Anomalies(vs []api.Verification) []string {
	if len(vs) == 0 {
		return nil
	}
	current := vs[0].Status
	if current.RulesDigest == "" || current.Artifact == nil || current.Artifact.URI == "" || current.Phase != "Succeeded" {
		return nil
	}
	var sizes, tables, durations []float64
	seen := map[[2]string]bool{}
	for i := range vs {
		if (current.Artifact.Format == "xbcloud" || current.Artifact.SizeBytes <= 0 || len(sizes) >= 15) && (current.Statistics == nil || len(tables) >= 15) && (current.RestoreDuration == "" || len(durations) >= 15) {
			break
		}
		s := vs[i].Status
		a := s.Artifact
		if a == nil || a.URI == "" || s.PolicyUID != current.PolicyUID || s.Phase != "Succeeded" && s.Phase != "Failed" {
			continue
		}
		key := [2]string{a.URI, a.VersionID}
		if seen[key] {
			continue
		}
		seen[key] = true
		if s.Phase != "Succeeded" || s.RulesDigest != current.RulesDigest || a.Format != current.Artifact.Format || s.Scope != current.Scope {
			continue
		}
		if a.Format != "xbcloud" && a.SizeBytes > 0 {
			sizes = append(sizes, float64(a.SizeBytes))
		}
		if s.Statistics != nil {
			tables = append(tables, float64(s.Statistics.Tables))
		}
		if d, e := time.ParseDuration(s.RestoreDuration); e == nil && d > 0 {
			durations = append(durations, d.Seconds())
		}
	}
	var out []string
	compare := func(samples []float64, known bool, low, high float64, reason string) {
		if !known || len(samples) < 6 {
			return
		}
		history := samples[1:min(15, len(samples))]
		sort.Float64s(history)
		n := len(history)
		median := (history[(n-1)/2] + history[n/2]) / 2
		if median > 0 && (samples[0] < median*low || high > 0 && samples[0] > median*high) {
			out = append(out, reason)
		}
	}
	compare(sizes, current.Artifact.SizeBytes > 0, 0.7, 2, "BackupSizeChanged")
	compare(tables, current.Statistics != nil, 0.9, 0, "TableCountDropped")
	d, _ := time.ParseDuration(current.RestoreDuration)
	compare(durations, d > 0, 0, 2, "RestoreSlower")
	return out
}
