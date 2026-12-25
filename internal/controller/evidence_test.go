package controller

import (
	"context"
	"errors"
	"testing"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/pkg/checks"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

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
