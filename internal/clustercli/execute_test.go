package clustercli

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func testClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := api.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func TestParse(t *testing.T) {
	for _, bad := range []string{"verify --policy db --backup b", "backup --policy db --from file", "backup --policy db --wait --wait-verified", "restore --policy db --latest-verified", "list --backup b", "backup --policy db --timeout 0"} {
		if _, err := parse(strings.Fields(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	o, err := parse(strings.Fields("verify --backup before -n prod --context dev --output json"))
	if err != nil || o.context != "dev" || o.namespace != "prod" || o.backup != "before" {
		t.Fatal(o, err)
	}
}
func TestDisabledAndCancelled(t *testing.T) {
	c := testClient(t, &api.BackupPolicy{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "prod"}})
	for _, cmd := range []string{"backup --policy db --wait-verified", "restore --policy db --latest-verified --target-url-secret recovery"} {
		o, err := parse(strings.Fields(cmd + " -n prod"))
		if err != nil {
			t.Fatal(err)
		}
		if got := o.run(t.Context(), c, strings.NewReader("no\n"), io.Discard); got != 2 {
			t.Fatal(got)
		}
	}
	var list api.BackupList
	if err := c.List(t.Context(), &list); err != nil || len(list.Items) > 0 {
		t.Fatal("unwanted backup", err)
	}
}
func TestWaitVerified(t *testing.T) {
	b := &api.Backup{ObjectMeta: metav1.ObjectMeta{Name: "backup", Namespace: "prod", UID: "one"}}
	b.Status.Phase = "Succeeded"
	b.Status.Verification = &api.BackupVerification{Ref: "check"}
	v := &api.Verification{ObjectMeta: metav1.ObjectMeta{Name: "check", Namespace: "prod"}, Spec: api.VerificationSpec{BackupRef: "backup"}}
	v.Status.Phase = "Succeeded"
	v.Status.BackupUID = "one"
	b.Status.Artifact = &api.Artifact{URI: "s3://bucket/backup.dump", SizeBytes: 123, Format: "pg_dump_custom", VersionID: "v1", Checksum: &api.Hash{Algorithm: "sha256", Value: strings.Repeat("a", 64)}}
	v.Status.Artifact = b.Status.Artifact.DeepCopy()
	for _, mutate := range []func(*api.Verification){
		func(x *api.Verification) { x.Status.BackupUID = "other" },
		func(x *api.Verification) { x.Status.Artifact = nil },
		func(x *api.Verification) { x.Status.Artifact.Checksum.Value = strings.Repeat("b", 64) },
		func(x *api.Verification) { x.Status.Artifact.VersionID = "v2" },
		func(x *api.Verification) { x.Status.Artifact.URI = "s3://bucket/other.dump" },
	} {
		bad := v.DeepCopy()
		bad.Labels = map[string]string{"restora.sh/backup-uid": "one"}
		mutate(bad)
		if got := waitFor(t.Context(), testClient(t, b, bad), b.DeepCopy(), true, time.Millisecond); got != 1 {
			t.Fatalf("mismatched backup accepted: %d", got)
		}
	}
	for _, tc := range []struct {
		uid   string
		phase string
		code  int
	}{{"one", "Succeeded", 0}, {"other", "Succeeded", 1}, {"one", "Running", 4}} {
		v.Labels = map[string]string{"restora.sh/backup-uid": tc.uid}
		v.Status.Phase = tc.phase
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		got := waitFor(ctx, testClient(t, b, v), b.DeepCopy(), true, time.Millisecond)
		cancel()
		if got != tc.code {
			t.Fatal(tc, got)
		}
	}
}
func TestUncertainRestore(t *testing.T) {
	r := &api.Restore{ObjectMeta: metav1.ObjectMeta{Name: "restore", Namespace: "prod", UID: "op"}}
	r.Status.Phase = "OutcomeUnknown"
	if got := waitFor(t.Context(), testClient(t, r), r.DeepCopy(), false, time.Millisecond); got != 5 {
		t.Fatal(got)
	}
}

func TestUnavailableBackup(t *testing.T) {
	for _, stage := range []string{"Pruning", "Pruned", "PruneFailed"} {
		t.Run(stage, func(t *testing.T) {
			b := &api.Backup{ObjectMeta: metav1.ObjectMeta{Name: "copy", Namespace: "ns", UID: "one"}}
			b.Status.Phase = "Succeeded"
			b.Status.Stage = stage
			b.Status.Verification = &api.BackupVerification{Phase: "Succeeded", Ref: "old"}
			if got := describe(b); got.Phase != stage || got.Verified != "" {
				t.Fatal(got)
			}
			for _, verified := range []bool{false, true} {
				if code := waitFor(t.Context(), testClient(t, b), b.DeepCopy(), verified, time.Millisecond); code != 6 {
					t.Fatalf("expected unavailable, got %d", code)
				}
			}
		})
	}
}

func TestPreviewGuards(t *testing.T) {
	for _, args := range []string{"restore --policy p --plan --yes", "restore --policy p --plan --wait", "doctor --policy p --wait"} {
		if _, err := parse(strings.Fields(args)); err == nil {
			t.Fatal(args)
		}
	}
	p := &api.BackupPolicy{ObjectMeta: metav1.ObjectMeta{Name: "p", Generation: 2}}
	p.Status.ObservedGeneration = 1
	p.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: "True"}}
	c := testClient(t, p)
	var output strings.Builder
	o := options{command: "doctor", policy: "p", output: "json"}
	if o.run(context.Background(), c, nil, &output) == 0 || !strings.Contains(output.String(), "Outdated") {
		t.Fatal(output.String())
	}
}

func TestVerificationCoverage(t *testing.T) {
	for _, tc := range []struct {
		summary *api.Summary
		want    string
	}{
		{nil, "unknown"},
		{&api.Summary{}, "none"},
		{&api.Summary{Total: 1, Passed: 1}, "1/1 passed"},
		{&api.Summary{Total: 1, Warnings: 1}, "0/1 passed, 0 failed, 1 with warnings, 0 skipped"},
	} {
		v := &api.Verification{}
		v.Status.Summary = tc.summary
		if got := describe(v).DataChecks; got != tc.want {
			t.Fatal(got)
		}
		for _, format := range []string{"table", "html"} {
			var out strings.Builder
			h := historyReport{Runs: []historyRow{{Summary: tc.summary}}}
			if (options{output: format}).writeHistory(&out, h) != 0 || !strings.Contains(out.String(), tc.want) {
				t.Fatal(out.String())
			}
		}
	}
}
