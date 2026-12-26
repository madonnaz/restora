package controller

import (
	"context"
	"fmt"
	"k8s.io/utils/ptr"
	"testing"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	batch "k8s.io/api/batch/v1"
	v "k8s.io/api/core/v1"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestCleanupReservations(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	for _, fn := range []func(*runtime.Scheme) error{api.AddToScheme, batch.AddToScheme, v.AddToScheme} {
		if err := fn(scheme); err != nil {
			t.Fatal(err)
		}
	}
	limit := int32(1)
	p := &api.BackupPolicy{ObjectMeta: m.ObjectMeta{Name: "policy", Namespace: "test", UID: "policy-uid", Generation: 1}, Spec: api.BackupPolicySpec{Storage: api.Storage{S3: &api.S3{Bucket: "bucket"}}, Retention: &api.Retention{Enabled: ptr.To(true), KeepLast: 1, MaxDeletesPerRun: &limit}}}
	builder := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.Backup{}).WithObjects(p)
	for i := range 6 {
		id := fmt.Sprintf("b%d", i)
		ts := m.NewTime(time.Date(2026, 1, 1, 0, i, 0, 0, time.UTC))
		path := "s3://bucket/policy/2026/01/01/" + id + "/"
		b := &api.Backup{ObjectMeta: m.ObjectMeta{Name: id, Namespace: "test", UID: types.UID(id)}, Status: api.BackupStatus{OperationStatus: api.OperationStatus{Phase: "Succeeded", PolicyUID: string(p.UID), StartedAt: &ts, CompletedAt: &ts}, Artifact: &api.Artifact{URI: path + "backup.dump", ManifestURI: path + "manifest.json", SizeBytes: 42, Checksum: &api.Hash{Value: "digest"}}}}
		if i == 0 {
			b.Annotations = map[string]string{"restora.sh/pinned": "true"}
		}
		if i == 4 {
			b.Status.Verification = &api.BackupVerification{Phase: "Succeeded"}
		}
		builder.WithObjects(b)
	}
	builder.WithObjects(&api.Restore{ObjectMeta: m.ObjectMeta{Name: "restore", Namespace: "test"}, Spec: api.RestoreSpec{BackupRef: "b1"}})
	c := &Controller{Client: builder.Build(), Image: "runner:17"}
	list := func() []api.Backup {
		var l api.BackupList
		if err := c.List(ctx, &l); err != nil {
			t.Fatal(err)
		}
		return l.Items
	}
	check := func(want int) {
		t.Helper()
		if err := c.cleanup(ctx, p, list(), nil, RulesDigest(p), false); err != nil {
			t.Fatal(err)
		}
		var jobs batch.JobList
		if err := c.List(ctx, &jobs); err != nil || len(jobs.Items) != want {
			t.Fatalf("jobs %v, err %v, policy %+v", len(jobs.Items), err, p.Status)
		}
		for _, b := range list() {
			if unavailable(&b) != (want == 1 && b.Name == "b2") {
				t.Fatalf("unexpected reservation %s: %s", b.Name, b.Status.Stage)
			}
		}
	}
	check(0)
	if s := p.Status.Retention; s == nil || s.PlannedDeletes != 1 || s.ProtectedBackups != 4 || s.DeletionCandidates != 2 || s.ReclaimableBytes != 84 {
		t.Fatalf("dry run %+v", s)
	}
	p.Spec.Retention.DryRun = ptr.To(false)
	if err := c.Update(ctx, p); err != nil {
		t.Fatal(err)
	}
	check(1)
	check(1)
}
