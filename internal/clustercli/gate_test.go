package clustercli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/controller"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestReviewMissingPolicies(t *testing.T) {
	for _, args := range []string{"history --input local --policy db", "gate --policy a,", "history --policy db --since -1d", "history --policy db --limit 0"} {
		if _, err := parse(strings.Fields(args)); err == nil {
			t.Fatal(args)
		}
	}
	o, err := parse(strings.Fields("gate --policy a,b --output json"))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if o.review(t.Context(), testClient(t), &out) != 1 || strings.Count(out.String(), "PolicyNotFound") != 2 {
		t.Fatal(out.String())
	}
}
func TestGateFreshness(t *testing.T) {
	now := time.Now()
	stamp := m.NewTime(now.Add(-time.Hour))
	p := &api.BackupPolicy{ObjectMeta: m.ObjectMeta{Name: "db", UID: "policy"}}
	p.Spec.Verification = &api.VerificationSettings{Enabled: true, Objectives: &api.RecoveryObjectives{MaxVerificationAge: "1h"}}
	p.Status.Conditions = []m.Condition{{Type: "Ready", Status: "True"}}
	a := &api.Artifact{URI: "s3://bucket/external"}
	p.Status.LastVerifiedBackup = &api.Snapshot{Artifact: a, VerifiedAt: &stamp}
	v := api.Verification{}
	v.Status.PolicyUID = "policy"
	v.Status.Phase = "Succeeded"
	v.Status.CompletedAt = &stamp
	v.Status.RulesDigest = controller.RulesDigest(p)
	v.Status.Artifact = a
	v.Status.Summary = &api.Summary{}
	runs := []api.Verification{v}
	if g := evaluate(p, runs, now, nil); g.Status != "PASS" {
		t.Fatal(g)
	}
	if g := evaluate(p, runs, now.Add(time.Second), nil); !slices.Contains(g.Reasons, "VerificationExpired") {
		t.Fatal(g)
	}
	pending := api.Verification{ObjectMeta: m.ObjectMeta{Labels: map[string]string{"restora.sh/policy-uid": "policy"}}}
	if g := evaluate(p, records(p, append(runs, pending)), now, nil); !slices.Contains(g.Reasons, "VerificationPending") {
		t.Fatal(g)
	}
	pending = api.Verification{Spec: api.VerificationSpec{PolicyRef: "db"}}
	if g := evaluate(p, records(p, append(runs, pending)), now, nil); !slices.Contains(g.Reasons, "VerificationPending") {
		t.Fatal(g)
	}
	runs[0].Status.RulesDigest = ""
	if g := evaluate(p, runs, now, nil); g.Copy != "" || !slices.Contains(g.Reasons, "ChecksChanged") {
		t.Fatal(g)
	}
}
func TestLocalHistory(t *testing.T) {
	dir := t.TempDir()
	const doc = `{"kind":"RestoraVerificationReport","schemaVersion":1,"name":"Standalone","location":"<script>","phase":"Failed","finished":"2026-01-01T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "one.json"), []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	o, err := parse([]string{"history", "--input", dir, "--format", "html"})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if o.localHistory(&out) != 0 || !strings.Contains(out.String(), "&lt;script&gt;") || strings.Contains(out.String(), "<script>") {
		t.Fatal(out.String())
	}
}

func TestGateRefusesDeletingEvidence(t *testing.T) {
	p, v, st := externalEvidence()
	if g := evaluate(p, []api.Verification{*v}, time.Now(), st); g.Status != "PASS" {
		t.Fatal(g)
	}
	now := m.Now()
	v.DeletionTimestamp = &now
	if g := evaluate(p, []api.Verification{*v}, time.Now(), st); g.Copy != "" || g.Status != "FAIL" {
		t.Fatal(g)
	}
	v.DeletionTimestamp = nil
	p.DeletionTimestamp = &now
	if g := evaluate(p, []api.Verification{*v}, time.Now(), st); !slices.Contains(g.Reasons, "PolicyDeleting") {
		t.Fatal(g)
	}
}

func externalEvidence() (*api.BackupPolicy, *api.Verification, *api.BackupStorage) {
	p := &api.BackupPolicy{ObjectMeta: m.ObjectMeta{Name: "db", UID: "policy"}}
	p.Spec.Source.ExistingBackups = &api.ExistingBackups{}
	p.Spec.Verification = &api.VerificationSettings{Enabled: true}
	p.Spec.Storage.Ref = "store"
	p.Status.Conditions = []m.Condition{{Type: "Ready", Status: "True"}}
	storage := &api.BackupStorage{ObjectMeta: m.ObjectMeta{Name: "store", Generation: 1, UID: "storage"}}
	storage.Status.ObservedGeneration = 1
	storage.Status.Conditions = []m.Condition{{Type: "Ready", Status: "True", ObservedGeneration: 1}}
	stamp := m.NewTime(time.Now().Add(-time.Hour))
	a := &api.Artifact{URI: "s3://bucket/external"}
	p.Status.LastVerifiedBackup = &api.Snapshot{Artifact: a, VerifiedAt: &stamp}
	v := &api.Verification{ObjectMeta: m.ObjectMeta{Name: "success", UID: "verification"}}
	v.Status.Phase = "Succeeded"
	v.Status.PolicyUID = "policy"
	v.Status.RulesDigest = controller.RulesDigest(p, storage)
	v.Status.CompletedAt = &stamp
	v.Status.LastModified = &stamp
	v.Status.Summary = &api.Summary{}
	v.Status.Artifact = a
	return p, v, storage
}

func TestStorageIdentityInCLI(t *testing.T) {
	p, v, st := externalEvidence()
	for _, tc := range []struct{ command, current, changed string }{
		{"gate", `"status":"PASS"`, "ChecksChanged"},
		{"history", `"rules":"current"`, `"rules":"changed"`},
		{"doctor", v.Status.RulesDigest, "ChecksChanged"},
	} {
		o := options{command: tc.command, policy: p.Name, output: "json", limit: 20}
		for _, changed := range []bool{false, true} {
			storage := st.DeepCopy()
			expected, code := tc.current, 0
			if changed {
				storage.Generation++
				expected = tc.changed
				if tc.command != "history" {
					code = 1
				}
			}
			var out strings.Builder
			got := o.run(t.Context(), testClient(t, p, v, storage), nil, &out)
			if got != code || !strings.Contains(out.String(), expected) {
				t.Fatalf("%s, changed=%v: %d %s", tc.command, changed, got, out.String())
			}
		}
	}
}

func TestPendingManualBackupAssociation(t *testing.T) {
	b := &api.Backup{ObjectMeta: m.ObjectMeta{Name: "backup", UID: "uid"}}
	b.Status.PolicyUID = "policy"
	v := &api.Verification{ObjectMeta: m.ObjectMeta{Name: "queued"}, Spec: api.VerificationSpec{BackupRef: "backup"}}
	p := &api.BackupPolicy{ObjectMeta: m.ObjectMeta{Name: "db", UID: "policy"}}
	p.Spec.Verification = &api.VerificationSettings{Enabled: true}
	list, err := verificationList(t.Context(), testClient(t, b, v), "")
	if err != nil {
		t.Fatal(err)
	}
	if g := evaluate(p, records(p, list), time.Now(), nil); !slices.Contains(g.Reasons, "VerificationPending") {
		t.Fatal(g)
	}
	b.CreationTimestamp = m.Now()
	list, err = verificationList(t.Context(), testClient(t, b, v), "")
	if err != nil || len(records(p, list)) != 0 {
		t.Fatal(list, err)
	}
}

type previewTimeout struct{ client.Client }

func (c previewTimeout) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*api.BackupList); ok {
		return apierrors.NewTimeoutError("timeout", 0)
	}
	return c.Client.List(ctx, list, opts...)
}
func TestGatePreviewTimeout(t *testing.T) {
	p, v, st := externalEvidence()
	p.Spec.Source = api.Source{Postgres: &api.Postgres{}}
	v.Status.RulesDigest = controller.RulesDigest(p, st)
	v.Status.BackupUID = "bk"
	p.Status.LastVerifiedBackup.UID = "bk"
	a := v.Status.Artifact
	a.Format = "pg_dump_custom"
	a.SizeBytes = 100
	a.Checksum = &api.Hash{Algorithm: "sha256", Value: strings.Repeat("a", 64)}
	o := options{command: "gate", policy: p.Name, output: "json"}
	var out strings.Builder
	if code := o.review(t.Context(), previewTimeout{testClient(t, p, v, st)}, &out); code != 4 {
		t.Fatal(code, out.String())
	}
}

func TestGateRequiresCurrentStorageProbe(t *testing.T) {
	p, v, st := externalEvidence()
	for _, change := range []func(*api.BackupStorage){
		func(s *api.BackupStorage) { s.Status.Conditions = nil },
		func(s *api.BackupStorage) { s.Status.ObservedGeneration = 0 },
		func(s *api.BackupStorage) { s.Status.Conditions[0].Status = m.ConditionUnknown },
	} {
		s := st.DeepCopy()
		change(s)
		if g := evaluate(p, []api.Verification{*v}, time.Now(), s); !slices.Contains(g.Reasons, "StorageReadinessUnknown") {
			t.Fatal(g)
		}
	}
}

func TestTransportDeadline(t *testing.T) {
	if got := apiError(t.Context(), context.DeadlineExceeded); got != 4 {
		t.Fatal(got)
	}
}

func TestGateRejectsInvalidEvidenceTimesWithoutObjectives(t *testing.T) {
	now := time.Now()
	future := m.NewTime(now.Add(time.Hour))
	for _, field := range []string{"completion", "missing upload", "future upload", "snapshot"} {
		t.Run(field, func(t *testing.T) {
			p, v, st := externalEvidence()
			switch field {
			case "completion":
				v.Status.CompletedAt = &future
				p.Status.LastVerifiedBackup.VerifiedAt = &future
			case "missing upload":
				v.Status.LastModified = nil
			case "future upload":
				v.Status.LastModified = &future
			case "snapshot":
				p.Status.LastVerifiedBackup.CreatedAt = &future
			}
			if g := evaluate(p, []api.Verification{*v}, now, st); g.Status != "FAIL" || !slices.Contains(g.Reasons, "InvalidEvidenceTime") {
				t.Fatal(g)
			}
		})
	}
}
