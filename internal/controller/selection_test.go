package controller

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/run"
	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func verificationFixture(t *testing.T, objects ...client.Object) *Controller {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, fn := range []func(*runtime.Scheme) error{api.AddToScheme, core.AddToScheme, batch.AddToScheme} {
		if err := fn(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return &Controller{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).WithStatusSubresource(&api.Verification{}, &api.BackupPolicy{}, &api.Backup{}, &api.Restore{}).Build()}
}
func metadata(name string) m.ObjectMeta {
	return m.ObjectMeta{Namespace: "ns", Name: name, UID: types.UID(name), Generation: 1}
}
func fixturePolicy() *api.BackupPolicy {
	return &api.BackupPolicy{ObjectMeta: metadata("p"), Spec: api.BackupPolicySpec{Storage: api.Storage{S3: &api.S3{Bucket: "bucket"}}, Source: api.Source{Postgres: &api.Postgres{}}, Verification: &api.VerificationSettings{Enabled: true}}}
}
func fixtureCopy(name string, sec int64) (*api.Backup, *api.Verification) {
	ts := m.NewTime(time.Unix(sec, 0))
	status := api.OperationStatus{Phase: "Succeeded", PolicyUID: "p", StartedAt: &ts, CompletedAt: &ts}
	path := "s3://bucket/p/" + name + "/"
	a := &api.Artifact{URI: path + "backup.dump", ManifestURI: path + "manifest.json", VersionID: "v1", Format: "pg_dump_custom", SizeBytes: 123, Checksum: &api.Hash{Algorithm: "sha256", Value: strings.Repeat("a", 64)}}
	b := &api.Backup{ObjectMeta: metadata(name), Spec: api.BackupSpec{PolicyRef: "p"}, Status: api.BackupStatus{OperationStatus: status, Artifact: a, Engine: &api.SourceInfo{MajorVersion: "17"}, Verification: &api.BackupVerification{Phase: "Succeeded", Ref: "check-" + name}}}
	status.BackupUID = name
	v := &api.Verification{ObjectMeta: metadata("check-" + name), Status: api.VerificationStatus{OperationStatus: status, Artifact: a.DeepCopy()}}
	v.Status.Summary = &api.Summary{}
	v.Status.RulesDigest = RulesDigest(fixturePolicy())
	return b, v
}

func TestLatestVerifiedRechecksEvidence(t *testing.T) {
	old, pass := fixtureCopy("old", 1)
	recent, v := fixtureCopy("recent", 2)
	r := &api.Restore{ObjectMeta: metadata("restore"), Spec: api.RestoreSpec{PolicyRef: "p"}}
	failed := v.DeepCopy()
	failed.ObjectMeta = metadata("failed")
	failed.Status.Phase = "Failed"
	later := m.NewTime(time.Unix(3, 0))
	failed.Status.CompletedAt = &later
	c := verificationFixture(t, fixturePolicy(), recent, v, failed, old, pass)
	var resolved plan
	if err := c.resolve(context.Background(), r, &resolved); err != nil || resolved.Task.BackupUID != "old" || resolved.Task.VersionID != "v1" {
		t.Fatal(resolved, err)
	}
	for _, change := range []func(*api.Verification){
		func(v *api.Verification) { v.Status.Summary = nil },
		func(v *api.Verification) { v.Status.Artifact.VersionID = "v2" },
		func(v *api.Verification) { v.Status.Artifact.SizeBytes++ },
		func(v *api.Verification) { v.Status.Artifact.Format = "pg_dump_plain" },
		func(v *api.Verification) { v.Status.Artifact.Checksum.Value = "changed" },
		func(v *api.Verification) { v.Status.PolicyUID = "foreign" },
		func(v *api.Verification) { v.Status.BackupUID = "other" },
	} {
		wrong := v.DeepCopy()
		change(wrong)
		c = verificationFixture(t, fixturePolicy(), recent, wrong)
		if err := c.resolve(context.Background(), r, &plan{}); err == nil || err.Error() != "NoVerifiedBackup" {
			t.Fatal(err)
		}
	}
}

func TestMissingPlanDoesNotRetargetRestore(t *testing.T) {
	b, v := fixtureCopy("new", 1)
	r := &api.Restore{ObjectMeta: metadata("restore"), Spec: api.RestoreSpec{PolicyRef: "p"}}
	r.Status.Phase = "Running"
	r.Status.JobRef = "prior"
	c := verificationFixture(t, fixturePolicy(), r, b, v)
	ctx := context.Background()
	if _, err := c.operation(ctx, r, &r.Status.OperationStatus); err != nil || r.Status.Phase != "OutcomeUnknown" {
		t.Fatal(err, r.Status)
	}
	var plans core.ConfigMapList
	if err := c.List(ctx, &plans); err != nil || len(plans.Items) != 0 {
		t.Fatal(err, plans)
	}
}

func TestPausedExplicitCheck(t *testing.T) {
	p := fixturePolicy()
	p.Spec.Suspend = true
	b, _ := fixtureCopy("manual", 1)
	b.Status.Verification = nil
	b.Annotations = map[string]string{"restora.sh/verify-now": "true"}
	other, _ := fixtureCopy("scheduled", 2)
	other.Status.Verification = nil
	c := verificationFixture(t, p, b, other)
	ctx := context.Background()
	if _, err := c.policy(ctx, p); err != nil {
		t.Fatal(err)
	}
	var vs api.VerificationList
	if err := c.List(ctx, &vs); err != nil || len(vs.Items) != 1 || vs.Items[0].Spec.BackupRef != "manual" {
		t.Fatal(err, vs)
	}
}

func TestPolicyUsesCompletionAndSnapshotTime(t *testing.T) {
	p := fixturePolicy()
	b, v := fixtureCopy("latest", 3)
	older, check := fixtureCopy("older", 1)
	check.CreationTimestamp = m.NewTime(time.Unix(4, 0))
	check.Status.Phase = "Failed"
	check.Status.CompletedAt = &check.CreationTimestamp
	b.CreationTimestamp = m.NewTime(time.Unix(1, 0))
	older.CreationTimestamp = m.NewTime(time.Unix(2, 0))
	c := verificationFixture(t, p, b, v, older, check)
	if _, err := c.policy(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	s := p.Status
	if s.LastVerifiedBackup == nil || s.LastVerifiedBackup.UID != "latest" || s.LastSuccessfulBackup.UID != "latest" || s.LastBackupAttempt.UID != "older" || metaReason(s.CommonStatus, "Ready") != "Failed" {
		t.Fatal(s)
	}
}

func TestExternalFailureInvalidatesSameKey(t *testing.T) {
	_, a := fixtureCopy("one", 3)
	_, b := fixtureCopy("two", 2)
	for _, v := range []*api.Verification{a, b} {
		v.Status.BackupUID = ""
		v.Status.LastModified = v.Status.StartedAt
	}
	failed := a.DeepCopy()
	failed.Status.Phase = "Failed"
	got := externalSnapshot([]api.Verification{*failed, *a, *b}, "p", a.Status.RulesDigest)
	if got == nil || got.Artifact.URI != b.Status.Artifact.URI {
		t.Fatal(got)
	}
}

func TestRetentionDefersAfterConcurrentFailure(t *testing.T) {
	p := fixturePolicy()
	b, check := fixtureCopy("backup", 2)
	c := verificationFixture(t, p, b, check)
	ctx := context.Background()
	var copies api.BackupList
	var checks api.VerificationList
	if err := c.List(ctx, &copies); err != nil {
		t.Fatal(err)
	}
	if err := c.List(ctx, &checks); err != nil {
		t.Fatal(err)
	}
	assertCurrent := func(want bool) {
		t.Helper()
		got, err := c.retentionSnapshotCurrent(ctx, p, copies.Items, checks.Items)
		if err != nil || got != want {
			t.Fatalf("current=%v err=%v", got, err)
		}
	}
	assertCurrent(true)
	failed := check.DeepCopy()
	failed.ObjectMeta = metadata("new-failure")
	failed.Status.Phase = "Failed"
	if err := c.Create(ctx, failed); err != nil {
		t.Fatal(err)
	}
	assertCurrent(false)
}

func TestVerificationTimeoutOverrideKeepsChecks(t *testing.T) {
	p := fixturePolicy()
	p.Spec.Verification.Checks = []api.Check{{Name: "inherited"}}
	p.Spec.Verification.Timeout = "20m"
	b, _ := fixtureCopy("b", 1)
	c := verificationFixture(t, p, b)
	v := &api.Verification{ObjectMeta: metadata("v"), Spec: api.VerificationSpec{PolicyRef: "p"}}
	v.Spec.Timeout = "2m"
	for i, want := range []api.Name{"inherited", "additional"} {
		var got plan
		if err := c.resolve(context.Background(), v, &got); err != nil || got.Options.Timeout != "2m" || len(got.Task.Checks) != i+1 || got.Task.Checks[0].Name != "inherited" || got.Task.Checks[i].Name != want {
			t.Fatal(got, err)
		}
		v.Spec.Checks = []api.Check{{Name: "additional"}}
	}
}

func TestVerificationRejectsIncompleteResult(t *testing.T) {
	v := &api.Verification{ObjectMeta: metadata("v")}
	job := &batch.Job{ObjectMeta: metadata("job"), Status: batch.JobStatus{Succeeded: 1, Conditions: []batch.JobCondition{{Type: batch.JobComplete, Status: core.ConditionTrue}}}}
	job.OwnerReferences = []m.OwnerReference{{UID: v.UID, Controller: ptr.To(true)}}
	pod := &core.Pod{ObjectMeta: metadata("pod")}
	pod.OwnerReferences = []m.OwnerReference{{UID: job.UID, Controller: ptr.To(true)}}
	pod.Labels = map[string]string{"batch.kubernetes.io/job-name": job.Name}
	term := func(name, data string) []core.ContainerStatus {
		return []core.ContainerStatus{{Name: name, State: core.ContainerState{Terminated: &core.ContainerStateTerminated{Message: data}}}}
	}
	pod.Status.InitContainerStatuses = term("fetch", `{"version":1,"operation":"verify","stage":"Downloading","success":true,"artifact":{"uri":"s3://bucket/one"}}`)
	pod.Status.ContainerStatuses = term("runner", `{"version":1,"operation":"verify","stage":"Checking","success":true,"summary":{"total":0}}`)
	c := verificationFixture(t, job, pod)
	task := run.Task{Operation: "verify"}
	check := func(want bool) {
		t.Helper()
		got, err := c.job(context.Background(), v, "job", task, api.VerificationOptions{}, time.Minute)
		if err != nil || got == nil || got.Success != want || !want && got.Reason != "ResultMissing" {
			t.Fatal(got, err)
		}
	}
	check(true)
	task.Checks = []api.Check{{Name: "required"}}
	check(false)
	task.Checks = nil
	another := pod.DeepCopy()
	another.Name = "replacement"
	another.UID = "replacement"
	c = verificationFixture(t, job, pod, another)
	check(false)
}

func TestVerificationStatusIncludesStageTimings(t *testing.T) {
	ctx := t.Context()
	p := fixturePolicy()
	p.Status.ObservedGeneration = 1
	b, _ := fixtureCopy("b", 1)
	v := &api.Verification{ObjectMeta: metadata("v"), Spec: api.VerificationSpec{BackupRef: "b"}}
	job := &batch.Job{ObjectMeta: metadata("verify-v-1"), Status: batch.JobStatus{Succeeded: 1, Conditions: []batch.JobCondition{{Type: batch.JobComplete, Status: core.ConditionTrue}}}}
	job.OwnerReferences = []m.OwnerReference{{UID: v.UID, Controller: ptr.To(true)}}
	pod := &core.Pod{ObjectMeta: metadata("pod")}
	pod.OwnerReferences = []m.OwnerReference{{UID: job.UID, Controller: ptr.To(true)}}
	pod.Labels = map[string]string{"batch.kubernetes.io/job-name": job.Name}
	term := func(name, data string) []core.ContainerStatus {
		return []core.ContainerStatus{{Name: name, State: core.ContainerState{Terminated: &core.ContainerStateTerminated{Message: data}}}}
	}
	pod.Status.InitContainerStatuses = term("fetch", `{"version":1,"operation":"verify","stage":"Downloading","success":true,"downloadDuration":"2s","artifact":{"uri":"s3://bucket/p/b/backup.dump"}}`)
	pod.Status.ContainerStatuses = term("runner", `{"version":1,"operation":"verify","stage":"Checking","success":true,"summary":{"total":0},"restoreDuration":"3s","checksDuration":"4ms","truncated":true}`)
	c := verificationFixture(t, p, b, v, job, pod)
	var plan plan
	if err := c.resolve(ctx, v, &plan); err != nil {
		t.Fatal(err)
	}
	plan.Task.ReadOnly = true
	data, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	cm := &core.ConfigMap{ObjectMeta: metadata("plan-v"), Data: map[string]string{"plan": string(data)}}
	cm.OwnerReferences = job.OwnerReferences
	if err := c.Create(ctx, cm); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(v), v); err != nil {
		t.Fatal(err)
	}
	v.Status.Phase = "Running"
	if _, err := c.operation(ctx, v, &v.Status.OperationStatus); err != nil {
		t.Fatal(err)
	}
	if s := v.Status; s.Phase != "Succeeded" || s.DownloadDuration != "2s" || s.RestoreDuration != "3s" || s.ChecksDuration != "4ms" || !s.Truncated {
		t.Fatal(s)
	}
}

func TestExplicitRestoreUsesLatestEvidence(t *testing.T) {
	b, pass := fixtureCopy("copy", 1)
	fail := pass.DeepCopy()
	fail.ObjectMeta = metadata("recheck")
	fail.Status.Phase = "Failed"
	stamp := m.NewTime(time.Unix(2, 0))
	fail.Status.CompletedAt = &stamp
	for _, tc := range []struct {
		name     string
		evidence []client.Object
		want     string
	}{
		{"missing", nil, ""},
		{"verified", []client.Object{pass}, "True"},
		{"invalidated", []client.Object{pass, fail}, "False"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &api.Restore{ObjectMeta: metadata("restore"), Spec: api.RestoreSpec{BackupRef: "copy"}}
			c := verificationFixture(t, append([]client.Object{fixturePolicy(), b, r}, tc.evidence...)...)
			if _, err := c.operation(t.Context(), r, &r.Status.OperationStatus); err != nil {
				t.Fatal(err)
			}
			if s := r.Status.ResolvedBackup; s == nil || s.Verification != tc.want {
				t.Fatalf("resolved backup: %+v", s)
			}
			if (metaReason(r.Status.CommonStatus, "WarningsPresent") == "UnverifiedBackup") != (tc.want != "True") {
				t.Fatal(r.Status.Conditions)
			}
		})
	}
}

func TestExternalHistoryDoesNotResurrectInvalidatedArtifact(t *testing.T) {
	p := fixturePolicy()
	_, pass := fixtureCopy("external", 1)
	pass.Status.BackupUID = ""
	pass.Status.LastModified = pass.Status.StartedAt
	fail := pass.DeepCopy()
	fail.ObjectMeta = metadata("recheck")
	fail.Status.Phase = "Failed"
	stamp := m.NewTime(time.Unix(2, 0))
	fail.Status.CompletedAt = &stamp
	other := fail.DeepCopy()
	other.ObjectMeta = metadata("newest-failure")
	other.Status.Artifact.URI = "s3://bucket/other"
	later := m.NewTime(time.Unix(3, 0))
	other.Status.CompletedAt = &later
	c := verificationFixture(t, p, pass, fail, other)
	c.Config.History.FailedLimit = 1
	ctx := t.Context()
	var checks api.VerificationList
	if err := c.List(ctx, &checks); err != nil {
		t.Fatal(err)
	}
	if err := c.history(ctx, p, nil, checks.Items); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(fail), &api.Verification{}); err != nil {
		t.Fatalf("lost invalidation: %v", err)
	}
	if err := c.Delete(ctx, pass); err != nil {
		t.Fatal(err)
	}
	if err := c.List(ctx, &checks); err != nil {
		t.Fatal(err)
	}
	if err := c.history(ctx, p, nil, checks.Items); err != nil {
		t.Fatal(err)
	}
	if err := c.List(ctx, &checks); err != nil || len(checks.Items) != 1 || checks.Items[0].Name != other.Name {
		t.Fatal(err, checks.Items)
	}
}

func TestRetryDelayCannotExtendDeadline(t *testing.T) {
	p := fixturePolicy()
	v := &api.Verification{ObjectMeta: metadata("v"), Spec: api.VerificationSpec{PolicyRef: "p"}}
	b, _ := fixtureCopy("b", 1)
	c := verificationFixture(t, p, b, v)
	ctx := t.Context()
	if _, err := c.operation(ctx, v, &v.Status.OperationStatus); err != nil {
		t.Fatal(err)
	}
	old := m.NewTime(time.Now().Add(-time.Hour))
	future := m.NewTime(time.Now().Add(time.Minute))
	v.Status.Phase = "Retrying"
	v.Status.StartedAt = &old
	v.Status.NextRetryAt = &future
	if _, err := c.operation(ctx, v, &v.Status.OperationStatus); err != nil {
		t.Fatal(err)
	}
	if v.Status.Phase != "Failed" || v.Status.NextRetryAt != nil || metaReason(v.Status.CommonStatus, "Succeeded") != "DeadlineExceeded" {
		t.Fatal(v.Status)
	}
}

func TestJobUsesPlannedImage(t *testing.T) {
	p := fixturePolicy()
	b, _ := fixtureCopy("b", 1)
	v := &api.Verification{ObjectMeta: metadata("v"), Spec: api.VerificationSpec{BackupRef: "b"}}
	c := verificationFixture(t, p, b, v)
	ctx := t.Context()
	for _, img := range []string{"before:%s", "after:%s"} {
		c.Image = img
		if _, err := c.operation(ctx, v, &v.Status.OperationStatus); err != nil {
			t.Fatal(err)
		}
	}
	var job batch.Job
	if err := c.Get(ctx, key(v, v.Status.JobRef), &job); err != nil {
		t.Fatal(err)
	}
	for _, container := range append(job.Spec.Template.Spec.InitContainers, job.Spec.Template.Spec.Containers...) {
		if container.Image != "before:17" {
			t.Fatal(container.Image)
		}
	}
}

func TestRecheckEnforcesPolicyChecks(t *testing.T) {
	pol := fixturePolicy()
	required := api.Check{Name: "orders", TableExists: &api.Table{Table: "public.orders"}}
	pol.Spec.Verification.Checks = []api.Check{required}
	b, failed := fixtureCopy("new", 2)
	failed.Status.Phase = "Failed"
	old, pass := fixtureCopy("old", 1)
	pass.Status.RulesDigest = RulesDigest(pol)
	c := verificationFixture(t, pol, b, failed, old, pass)
	ctx := context.Background()
	for _, ref := range []api.VerificationSpec{{BackupRef: "new"}, {PolicyRef: "p"}} {
		v := &api.Verification{ObjectMeta: metadata("manual"), Spec: ref}
		extra := api.Check{Name: "users", TableExists: &api.Table{Table: "public.users"}}
		for _, checks := range [][]api.Check{nil, {required}, {extra}} {
			v.Spec.Checks = checks
			var p plan
			if err := c.resolve(ctx, v, &p); err != nil || p.Task.BackupUID != "new" || len(p.Task.Checks) == 0 || !equal(p.Task.Checks[0], required) {
				t.Fatal(err, p.Task.Checks)
			}
			if len(checks) > 0 && checks[0].Name == "users" && len(p.Task.Checks) != 2 {
				t.Fatal("extra check lost")
			}
		}
		extra.Name = required.Name
		v.Spec.Checks = []api.Check{extra}
		if err := c.resolve(ctx, v, &plan{}); err == nil || err.Error() != "PolicyCheckConflict" {
			t.Fatal(err)
		}
	}
	r := &api.Restore{ObjectMeta: metadata("restore"), Spec: api.RestoreSpec{PolicyRef: "p"}}
	var p plan
	if err := c.resolve(ctx, r, &p); err != nil || p.Task.BackupUID != "old" {
		t.Fatal(err, p.Task.BackupUID)
	}
}

func TestLatestVerifiedRequiresCurrentRules(t *testing.T) {
	p := fixturePolicy()
	b, v := fixtureCopy("old", 1)
	p.Spec.Verification.Checks = []api.Check{{Name: "one", SQL: &api.SQLCheck{Query: "SELECT 1"}}, {Name: "two"}}
	d := RulesDigest(p)
	checks := p.Spec.Verification.Checks
	checks[0], checks[1] = checks[1], checks[0]
	checks[0].Severity = "Error"
	p.Spec.TimeZone = "UTC"
	if RulesDigest(p) != d {
		t.Fatal("unrelated edits invalidated evidence")
	}
	checks[1].SQL.Query = "SELECT 2"
	if RulesDigest(p) == d {
		t.Fatal("SQL change ignored")
	}
	r := &api.Restore{ObjectMeta: metadata("restore"), Spec: api.RestoreSpec{PolicyRef: "p", Selection: "LatestVerified"}}
	for _, digest := range []string{"", d, RulesDigest(p)} {
		v.Status.RulesDigest = digest
		c := verificationFixture(t, p, b, v)
		_, err := PreviewRestore(t.Context(), c.Client, r)
		if (err == nil) != (digest == RulesDigest(p)) {
			t.Fatalf("%s: %v", digest, err)
		}
	}
}
func TestProfileRequiresExactMapping(t *testing.T) {
	c := &Controller{}
	p := plan{RunnerProfile: "geo"}
	p.Task.Major = "17"
	if c.selectImage(&p) == nil {
		t.Fatal("missing profile accepted")
	}
	c.Config.Runners.Profiles = map[string]map[string]string{"geo": {"17": "custom"}}
	if c.selectImage(&p) != nil || p.RunnerImage != "custom" {
		t.Fatal(p.RunnerImage)
	}
	p.Task.Major = "18"
	if c.selectImage(&p) == nil {
		t.Fatal("wrong version accepted")
	}
}
