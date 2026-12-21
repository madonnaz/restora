package observability

import (
	"testing"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/prometheus/client_golang/prometheus"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestProjection(t *testing.T) {
	r := prometheus.NewRegistry()
	c := register(r)
	ts := func(n int64) *metav1.Time { v := metav1.NewTime(time.Unix(n, 0)); return &v }
	p := api.BackupPolicy{ObjectMeta: metav1.ObjectMeta{Name: "payments", Namespace: "production", Generation: 2}}
	p.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, ObservedGeneration: 2}}
	p.Status.LastSuccessfulBackup = &api.Snapshot{CreatedAt: ts(300), SizeBytes: 42}
	p.Status.LastVerifiedBackup = &api.Snapshot{CreatedAt: ts(100), VerifiedAt: ts(200)}
	p.Status.LastVerificationAttempt = &api.Attempt{Phase: "Failed", CompletedAt: ts(350)}
	c.observe(&p)
	v := api.Verification{ObjectMeta: metav1.ObjectMeta{Namespace: p.Namespace, Labels: map[string]string{"restora.sh/policy": p.Name}}}
	v.Status.RestoreDuration = "1m"
	v.Status.StartedAt = ts(100)
	v.Status.CompletedAt = ts(200)
	v.Status.Phase = "Running"
	c.completed(&v, &v.Status.OperationStatus)
	v.Status.Phase = "Succeeded"
	c.completed(&v, &v.Status.OperationStatus)
	list, err := r.Gather()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"policy_ready": 1, "last_verified_backup_timestamp_seconds": 100, "last_successful_backup_timestamp_seconds": 300, "last_verification_success_timestamp_seconds": 200, "backup_size_bytes": 42, "operations_total": 1, "restore_duration_seconds": 60, "operation_duration_seconds": 100}
	for _, family := range list {
		m := family.Metric[0]
		key := family.GetName()[len("restora_"):]
		x := m.GetGauge().GetValue() + m.GetCounter().GetValue() + m.GetHistogram().GetSampleSum()
		if want[key] != x {
			t.Fatalf("%s got %v", key, x)
		}
		delete(want, key)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
	p.Spec.Source.ExistingBackups = &api.ExistingBackups{}
	p.Generation++
	c.observe(&p)
	list, err = r.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range list {
		switch family.GetName() {
		case "restora_policy_ready":
			if family.Metric[0].GetGauge().GetValue() != 0 {
				t.Fatal("stale ready")
			}
		case "restora_last_verified_backup_timestamp_seconds", "restora_last_successful_backup_timestamp_seconds":
			t.Fatal("unknown snapshot time exposed")
		}
	}
}
