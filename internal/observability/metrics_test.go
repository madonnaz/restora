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
	want := map[string]float64{"verified_backup_available": 1, "policy_suspended": 0, "policy_problem": 0, "verification_enabled": 0, "policy_ready": 1, "last_verified_backup_timestamp_seconds": 100, "last_successful_backup_timestamp_seconds": 300, "last_verification_success_timestamp_seconds": 200, "backup_size_bytes": 42, "operations_total": 1, "restore_duration_seconds": 60, "operation_duration_seconds": 100}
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

func TestMonitoringLifecycle(t *testing.T) {
	reg := prometheus.NewRegistry()
	c := register(reg)
	p := &api.BackupPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "orders", Generation: 3}}
	p.Spec.Source.ExistingBackups = &api.ExistingBackups{}
	p.Spec.Verification = &api.VerificationSettings{Enabled: true}
	upload := metav1.NewTime(time.Unix(500, 0))
	p.Status.LastModified = &upload
	p.Status.LastVerifiedBackup = &api.Snapshot{RestoreDuration: "1m2.5s"}
	p.Status.Conditions = []metav1.Condition{
		{Type: "VerificationHealthy", Status: metav1.ConditionFalse, ObservedGeneration: 3},
		{Type: "StorageReady", Status: metav1.ConditionFalse, ObservedGeneration: 2},
		{Type: "WarningsPresent", Status: metav1.ConditionTrue, ObservedGeneration: 3},
	}
	c.observe(p)
	assert := func(key, condition string, want float64) {
		t.Helper()
		families, err := reg.Gather()
		if err != nil {
			t.Fatal(err)
		}
		for _, family := range families {
			if family.GetName() != "restora_"+key {
				continue
			}
			for _, metric := range family.Metric {
				label := ""
				for _, pair := range metric.Label {
					if pair.GetName() == "condition" {
						label = pair.GetValue()
					}
				}
				if label != condition {
					continue
				}
				if got := metric.GetGauge().GetValue(); got != want {
					t.Errorf("%s %s got %v want %v", key, condition, got, want)
				}
				return
			}
		}
		if want >= 0 {
			t.Errorf("missing %s %s", key, condition)
		}
	}
	assert("policy_problem", "StorageReady", 0)
	assert("policy_problem", "VerificationHealthy", 1)
	assert("policy_problem", "WarningsPresent", 1)
	assert("verified_backup_available", "", 1)
	assert("verified_restore_duration_seconds", "", 62.5)
	assert("last_external_upload_timestamp_seconds", "", 500)
	assert("last_verified_backup_timestamp_seconds", "", -1)
	p.Spec.Suspend = true
	p.Spec.Verification.Enabled = false
	p.Status.LastVerifiedBackup = nil
	p.Status.LastModified = nil
	c.observe(p)
	assert("policy_suspended", "", 1)
	assert("verification_enabled", "", 0)
	assert("policy_problem", "VerificationHealthy", 0)
	assert("verified_backup_available", "", 0)
	assert("verified_restore_duration_seconds", "", -1)
	assert("last_external_upload_timestamp_seconds", "", -1)
	c.completed(&api.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: p.Namespace}, Spec: api.BackupSpec{PolicyRef: api.Name(p.Name)}}, &api.OperationStatus{Phase: "Failed"})
	c.forget(p.Namespace, p.Name)
	if families, err := reg.Gather(); err != nil || len(families) != 0 {
		t.Fatalf("stale policy series: %v %v", families, err)
	}
}
