package controller

import (
	"context"
	"errors"
	"testing"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/pkg/checks"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestStorageGenerationBindsEvidence(t *testing.T) {
	p := fixturePolicy()
	p.Spec.Storage = api.Storage{Ref: "store"}
	st := &api.BackupStorage{ObjectMeta: metadata("store")}
	st.Spec.S3.Bucket = "bucket"
	b, v := fixtureCopy("old", 1)
	c := verificationFixture(t, p, b, st)
	check := &api.Verification{ObjectMeta: metadata("manual"), Spec: api.VerificationSpec{BackupRef: "old"}}
	var planData plan
	if err := c.resolve(t.Context(), check, &planData); err != nil {
		t.Fatal(err)
	}
	v.Status.RulesDigest = planData.RulesDigest
	if planData.RulesDigest == "" || RulesDigest(p) != "" || RulesDigest(p, st) != planData.RulesDigest {
		t.Fatal("missing or unbound storage identity")
	}
	restore := &api.Restore{ObjectMeta: metadata("restore"), Spec: api.RestoreSpec{PolicyRef: "p"}}
	for _, change := range []string{"unchanged", "updated", "replaced"} {
		current := st.DeepCopy()
		switch change {
		case "updated":
			current.Generation++
		case "replaced":
			current.UID = "new"
		}
		c = verificationFixture(t, p, b, v, current)
		if _, err := PreviewRestore(t.Context(), c.Client, restore); (err == nil) != (change == "unchanged") {
			t.Fatalf("%s: %v", change, err)
		}
	}
}

func TestRetentionPreservesCurrentAndHistoricalPasses(t *testing.T) {
	p := fixturePolicy()
	p.Spec.Retention = &api.Retention{Enabled: ptr.To(true), KeepLast: 1, KeepLastVerified: ptr.To(api.Count(1))}
	old, pass := fixtureCopy("older", 1)
	newer, stale := fixtureCopy("newer", 2)
	_, later := fixtureCopy("later", 3)
	pass.Status.CompletedAt = later.Status.CompletedAt
	stale.Status.RulesDigest = "prior"
	c := verificationFixture(t, p, old, pass, newer, stale)
	if _, err := c.policy(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if s := p.Status.LastVerifiedBackup; s == nil || s.UID != "older" {
		t.Fatalf("expected older pass, got %+v", s)
	}
	if s := p.Status.Retention; s == nil || s.DeletionCandidates != 0 || s.ProtectedBackups != 2 {
		t.Fatalf("unexpected plan %+v", s)
	}
}

func TestRecoveryReadsLiveEvidence(t *testing.T) {
	p := fixturePolicy()
	b, pass := fixtureCopy("backup", 1)
	c := verificationFixture(t, p, b, pass)
	failed := pass.DeepCopy()
	failed.Status.Phase = "Failed"
	r := &api.Restore{ObjectMeta: metadata("restore"), Spec: api.RestoreSpec{PolicyRef: "p"}}
	c.reader = verificationFixture(t, p, b, failed).Client
	if err := c.resolve(t.Context(), r, &plan{}); err == nil || err.Error() != "NoVerifiedBackup" {
		t.Fatal(err)
	}
	changed := p.DeepCopy()
	changed.Spec.Verification.Checks = []api.Check{{Name: "new"}}
	c.reader = verificationFixture(t, changed, b, pass).Client
	if err := c.resolve(t.Context(), r, &plan{}); err == nil || err.Error() != "NoVerifiedBackup" {
		t.Fatal(err)
	}
}

type failingRead struct{ client.Client }

func (failingRead) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return context.DeadlineExceeded
}
func TestPreviewPropagatesAPIError(t *testing.T) {
	r := &api.Restore{ObjectMeta: metadata("restore"), Spec: api.RestoreSpec{PolicyRef: "p"}}
	if _, err := PreviewRestore(t.Context(), failingRead{}, r); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestMissingStorageRevokesSelection(t *testing.T) {
	p := fixturePolicy()
	p.Spec.Storage = api.Storage{Ref: "missing"}
	p.Status.LastVerifiedBackup = &api.Snapshot{UID: "old"}
	c := verificationFixture(t, p)
	if _, err := c.policy(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if p.Status.LastVerifiedBackup != nil || metaReason(p.Status.CommonStatus, "Ready") != "StorageNotFound" {
		t.Fatal(p.Status)
	}
}

func TestExecutedChecksMatchPlan(t *testing.T) {
	rules := []api.Check{{Name: "required", SQL: &api.SQLCheck{Query: "SELECT 1"}}}
	d := checks.Digest([]checks.Check{{Name: "required", Severity: "Error", SQL: &checks.SQL{Query: "SELECT 1"}}})
	if !matchesExecutedChecks(rules, d) || matchesExecutedChecks(rules, "") {
		t.Fatal("missing or valid digest misclassified")
	}
	rules[0].SQL.Query = "SELECT 0"
	if matchesExecutedChecks(rules, d) {
		t.Fatal("accepted different SQL with same check count")
	}
}
