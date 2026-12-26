package readiness

import (
	api "github.com/madonnaz/restora/api/v1alpha1"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	"slices"
	"testing"
	"time"
)

func TestObjectivesIndependentClocks(t *testing.T) {
	now := time.Unix(10000, 0)
	end, start := m.NewTime(now.Add(-time.Hour)), m.NewTime(now.Add(-time.Hour-time.Minute))
	v := &api.Verification{}
	v.Status.LastModified = &end
	v.Status.CompletedAt = &end
	v.Status.StartedAt = &start
	v.Status.RestoreDuration = "30s"
	limits := &api.RecoveryObjectives{MaxBackupAge: "2h", MaxVerificationAge: "1h", MaxRestoreDuration: "29s", MaxVerificationDuration: "59s"}
	got := Objectives(now, limits, &api.Snapshot{}, v)
	if !slices.Equal(got, []string{"UnknownSnapshotTime", "RestoreTooSlow", "VerificationTooSlow"}) {
		t.Fatal(got)
	}
	if got := Objectives(now.Add(time.Hour+1), limits, &api.Snapshot{CreatedAt: &end}, v); !slices.Equal(got, []string{"BackupTooOld", "VerificationExpired", "RestoreTooSlow", "VerificationTooSlow"}) {
		t.Fatal(got)
	}
}
func TestComparableSamples(t *testing.T) {
	vs := make([]api.Verification, 6)
	for i := range vs {
		s := &vs[i].Status
		s.Phase = "Succeeded"
		s.RulesDigest = "v1"
		s.PolicyUID = "p"
		s.Artifact = &api.Artifact{URI: "s3://bucket/key", VersionID: string(rune('a' + i)), SizeBytes: 100}
		s.Statistics = &api.Statistics{Tables: 100}
		s.RestoreDuration = "10s"
	}
	s := &vs[0].Status
	s.Artifact.SizeBytes = 69
	s.Statistics.Tables = 89
	s.RestoreDuration = "21s"
	if got := Anomalies(vs); !slices.Equal(got, []string{"BackupSizeChanged", "TableCountDropped", "RestoreSlower"}) {
		t.Fatal(got)
	}
	for _, change := range []func(*api.VerificationStatus){
		func(x *api.VerificationStatus) { x.RulesDigest = "other" },
		func(x *api.VerificationStatus) { x.Artifact.VersionID = "a" },
		func(x *api.VerificationStatus) { x.Phase = "Failed" },
		func(x *api.VerificationStatus) { x.PolicyUID = "other" },
	} {
		copy := vs[1].DeepCopy()
		change(&copy.Status)
		if got := Anomalies(append([]api.Verification{vs[0], *copy}, vs[2:]...)); len(got) != 0 {
			t.Fatal(got)
		}
	}
}
