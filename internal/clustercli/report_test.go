package clustercli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestReportSources(t *testing.T) {
	for _, args := range []string{"report", "report --format yaml --latest", "report --input - --latest", "report --policy p", "report --latest --verification v", "report --input foo --context dev"} {
		if _, err := parse(strings.Fields(args)); err == nil {
			t.Fatal(args)
		}
	}
	for _, args := range []string{"report --latest", "report --policy p --latest --format html", "report --verification v -n ns", "report --input -"} {
		if _, err := parse(strings.Fields(args)); err != nil {
			t.Fatal(args, err)
		}
	}
}

func TestReportPreservesFailedAttempt(t *testing.T) {
	v := &api.Verification{ObjectMeta: m.ObjectMeta{Name: "failed", Namespace: "ns", UID: "v", CreationTimestamp: m.NewTime(time.Unix(2, 0))}}
	v.Status.Phase = "Failed"
	v.Status.PolicyUID = "p"
	old := v.DeepCopy()
	old.Name = "previous"
	old.UID = "old"
	old.CreationTimestamp = m.NewTime(time.Unix(1, 0))
	old.Status.Phase = "Succeeded"
	old.Status.Summary = &api.Summary{}
	p := &api.BackupPolicy{ObjectMeta: m.ObjectMeta{Name: "db", UID: "p", Namespace: "ns"}}
	p.Status.LastVerificationAttempt = &api.Attempt{Name: "failed", UID: "v"}
	p.Status.LastVerifiedBackup = &api.Snapshot{Artifact: &api.Artifact{URI: "s3://bucket/previous"}}
	c := testClient(t, old, v, p)
	for _, args := range []string{"report --latest", "report --latest --policy db", "report --verification failed"} {
		o, err := parse(strings.Fields(args + " -n ns"))
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		if o.run(context.Background(), c, nil, &b) != 0 || !strings.Contains(b.String(), "ns/failed") || !strings.Contains(b.String(), ">Failed<") {
			t.Fatal(args)
		}
		if strings.Contains(b.String(), "s3://bucket/previous") != (o.policy != "") {
			t.Fatal("incorrect policy context")
		}
	}
	p.Status.LastVerificationAttempt.UID = "replaced"
	var b bytes.Buffer
	o := options{namespace: "ns", policy: "db", latest: true}
	if o.report(context.Background(), testClient(t, p, v), &b) == 0 || b.Len() > 0 {
		t.Fatal("accepted replaced verification")
	}
}
