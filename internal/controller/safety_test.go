package controller

import (
	"context"
	"testing"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/run"
	batch "k8s.io/api/batch/v1"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestLostRestoreJobIsNotRecreated(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := batch.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := Controller{Client: fake.NewClientBuilder().WithScheme(scheme).Build()}
	restore := &api.Restore{}
	restore.Namespace = "test"
	restore.Status.JobRef = "lost"
	ctx := context.Background()
	result, err := c.job(ctx, restore, "lost", run.Task{Operation: "restore"}, api.VerificationOptions{}, time.Minute)
	if err != nil || result == nil || result.Reason != "OutcomeUnknown" || result.Success {
		t.Fatal(result, err)
	}
	var jobs batch.JobList
	if err := c.List(ctx, &jobs); err != nil || len(jobs.Items) != 0 {
		t.Fatal("restore repeated", err)
	}
}

func TestHistoryProtectsUncertainAndForeignRestores(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := api.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	builder := fake.NewClientBuilder().WithScheme(scheme)
	for i, name := range []string{"foreign", "unknown", "pinned", "old", "new", "successful"} {
		r := &api.Restore{ObjectMeta: m.ObjectMeta{Name: name, Namespace: "test", UID: types.UID(name)}}
		stamp := m.NewTime(time.Unix(int64(i), 0))
		r.Status.OperationStatus = api.OperationStatus{Phase: "Failed", PolicyUID: "policy", CompletedAt: &stamp}
		switch name {
		case "foreign":
			r.Status.PolicyUID = "another"
		case "unknown":
			r.Status.Phase = "OutcomeUnknown"
		case "pinned":
			r.Annotations = map[string]string{"restora.sh/pinned": "true"}
		case "successful":
			r.Status.Phase = "Succeeded"
		}
		builder.WithObjects(r)
	}
	c := Controller{Client: builder.Build()}
	c.Config.History.FailedLimit = 1
	c.Config.History.SuccessfulLimit = 1
	ctx := context.Background()
	if err := c.history(ctx, &api.BackupPolicy{ObjectMeta: m.ObjectMeta{Namespace: "test", UID: "policy"}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	var rs api.RestoreList
	if err := c.List(ctx, &rs); err != nil || len(rs.Items) != 5 {
		t.Fatal(len(rs.Items), err)
	}
	for _, r := range rs.Items {
		if r.Name == "old" {
			t.Fatal("old failure retained")
		}
	}
}

func TestRunnerSelection(t *testing.T) {
	c := Controller{Image: "registry/postgres:%s"}
	c.Config.Runners.Percona = "registry/pxb:8.0"
	c.Config.Runners.Postgres = map[string]string{"17": "registry/custom:17"}
	for major, want := range map[string]string{"percona": "registry/pxb:8.0", "": "registry/custom:17", "17": "registry/custom:17", "16": "registry/postgres:16", "18": "registry/postgres:18"} {
		if got := c.image(major); got != want {
			t.Errorf("image(%q) = %q, want %q", major, got, want)
		}
	}
}
