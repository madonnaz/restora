package jobs

import (
	"encoding/json"
	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/run"
	"testing"
	"time"
)

func TestVerificationCredentialsOnlyReachDownloader(t *testing.T) {
	task := run.Task{Operation: "verify", UID: "demo"}
	if err := json.Unmarshal([]byte(`{"bucket":"example","auth":{"secretRef":{"name":"creds"},"ssl":{"caSecretRef":{"name":"ca"}}}}`), &task.S3); err != nil {
		t.Fatal(err)
	}
	cfg := Settings{}
	job, err := cfg.Build("job", "ns", "image", "runner", task, api.VerificationOptions{}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	p := job.Spec.Template.Spec
	if *p.AutomountServiceAccountToken || *job.Spec.BackoffLimit != 0 || len(p.InitContainers) != 1 || len(p.Containers) != 1 {
		t.Fatal("unexpected Job configuration")
	}
	if len(p.InitContainers[0].Env) <= 2 || len(p.InitContainers[0].VolumeMounts) != 2 {
		t.Fatal("missing fetch credentials")
	}
	box := p.Containers[0]
	if len(box.VolumeMounts) != 1 || box.VolumeMounts[0].Name != "work" || len(box.Env) != 2 || *box.SecurityContext.AllowPrivilegeEscalation || !*box.SecurityContext.ReadOnlyRootFilesystem {
		t.Fatal("sandbox is not isolated")
	}
	cfg.Security.AllowedSecrets = []string{"ca"}
	if _, err := cfg.Build("job", "ns", "image", "runner", task, api.VerificationOptions{}, time.Minute); err == nil {
		t.Fatal("forbidden Secret accepted")
	}
}

func TestPerconaSandboxIdentity(t *testing.T) {
	job, err := (Settings{}).Build("job", "ns", "image", "runner", run.Task{Operation: "verify", Major: "percona"}, api.VerificationOptions{}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	pod := job.Spec.Template.Spec
	if pod.InitContainers[0].VolumeMounts[0].MountPath != "/var/lib/mysql" || pod.Containers[0].VolumeMounts[0].MountPath != "/var/lib/mysql" {
		t.Fatal("expected the MySQL data volume in both containers")
	}
	sc := pod.SecurityContext
	if !*sc.RunAsNonRoot || *sc.RunAsUser != 1001 || *sc.RunAsGroup != 1001 || *sc.FSGroup != 1001 {
		t.Fatal("Percona must run as the image user")
	}
}
