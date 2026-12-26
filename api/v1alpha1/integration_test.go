//go:build integration

package v1alpha1

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

func TestAdmission(t *testing.T) {
	e := envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	cfg, err := e.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Stop(); err != nil {
			t.Error(err)
		}
	})
	scheme := runtime.NewScheme()
	if err := AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	paths, err := filepath.Glob("../../examples/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for resource := range strings.SplitSeq(string(data), "\n---\n") {
			var obj unstructured.Unstructured
			if err := yaml.UnmarshalStrict([]byte(resource), &obj.Object); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			seen[obj.GetKind()] = true
			obj.SetNamespace("default")
			if err := c.Create(ctx, &obj, client.DryRunAll, client.FieldValidation("Strict")); err != nil {
				t.Errorf("%s (%s %s): %v", path, obj.GetKind(), obj.GetName(), err)
			}
		}
	}
	for _, kind := range []string{"BackupStorage", "BackupPolicy", "Backup", "Verification", "Restore"} {
		if !seen[kind] {
			t.Errorf("missing public example for %s", kind)
		}
	}
	data, err := os.ReadFile("../../examples/existing-postgres.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var p BackupPolicy
	if err := yaml.UnmarshalStrict(data, &p); err != nil {
		t.Fatal(err)
	}
	p.Namespace = "default"
	if err := c.Create(ctx, &p); err != nil {
		t.Fatal(err)
	}
	for label, mutate := range map[string]func(*BackupPolicy){
		"empty-objectives": func(p *BackupPolicy) { p.Spec.Verification.Objectives = &RecoveryObjectives{} },
		"zero-objective":   func(p *BackupPolicy) { p.Spec.Verification.Objectives = &RecoveryObjectives{MaxBackupAge: "0s"} },
		"percona-profile": func(p *BackupPolicy) {
			p.Spec.Source.ExistingBackups.ExternalFormat = ExternalFormat{Format: "xbstream", Percona: &PerconaVersion{Version: "8.0.36"}}
			p.Spec.Verification.Checks = nil
			p.Spec.Verification.RunnerProfile = "postgis"
		},
		"mysql-with-postgres": func(p *BackupPolicy) {
			p.Spec.Source.ExistingBackups.Format = "mysqldump"
		},
		"wrong-engine": func(p *BackupPolicy) {
			p.Spec.Source.ExistingBackups.Format = "xbstream"
			p.Spec.Source.ExistingBackups.Compression = ""
		},
		"xbcloud-missing-inventory": func(p *BackupPolicy) {
			p.Spec.Source.ExistingBackups.ExternalFormat = ExternalFormat{Format: "xbcloud", Percona: &PerconaVersion{Version: "8.0.36"}}
		},
		"retention": func(p *BackupPolicy) { p.Spec.Retention = &Retention{KeepLast: 1} },
		"two-sources": func(p *BackupPolicy) {
			p.Spec.Source.Postgres = &Postgres{Connection: Connection{Auth: Auth{URLSecretRef: &KeyRef{Name: "db"}}}}
		},
		"disabled":   func(p *BackupPolicy) { p.Spec.Verification.Enabled = false },
		"bad-prefix": func(p *BackupPolicy) { p.Spec.Storage.Prefix = "a/../b" },
		"external-backup-time": func(p *BackupPolicy) {
			p.Spec.Verification.Checks = []Check{{Name: "fresh", DataFreshness: &Freshness{Column: Column{Table: Table{Table: "public.orders"}, Column: "created_at"}, RelativeTo: "BackupTime", MaxAge: "1h"}}}
		},
		"bad-compression": func(p *BackupPolicy) {
			level := int32(12)
			p.Spec.Source = Source{Postgres: &Postgres{Connection: Connection{Auth: Auth{URLSecretRef: &KeyRef{Name: "db"}}}, Options: &DumpOptions{Compression: &Compression{Algorithm: "gzip", Level: &level}}}}
		},
		"bad-count": func(p *BackupPolicy) {
			p.Spec.Verification.Checks = []Check{{Name: "count", RowCount: &RowCount{Table: Table{Table: "public.users"}}}}
		},
	} {
		t.Run(label, func(t *testing.T) {
			q := p.DeepCopy()
			mutate(q)
			if err := c.Update(ctx, q); !apierrors.IsInvalid(err) {
				t.Fatalf("expected Invalid, got %v", err)
			}
		})
	}
	restore := &Restore{
		ObjectMeta: metav1.ObjectMeta{Name: "external", Namespace: "default"},
		Spec: RestoreSpec{
			Target:   Target{Postgres: Connection{Auth: Auth{URLSecretRef: &KeyRef{Name: "recovery"}}}},
			Artifact: &ArtifactRef{ExternalFormat: ExternalFormat{Format: "pg_dump_custom", Postgres: &DatabaseVersion{Version: "17"}}, StorageRef: "s3", Path: "backup.dump"},
		},
	}
	for _, tc := range []struct {
		path   RelativePath
		format string
		digest Digest
	}{
		{"backup.dump", "pg_dump_custom", ""},
		{"../other.dump", "pg_dump_custom", Digest(strings.Repeat("a", 64))},
		{"backup.sql", "pg_dump_plain", Digest(strings.Repeat("a", 64))},
	} {
		a := restore.Spec.Artifact
		a.Path, a.Format, a.SHA256 = tc.path, tc.format, tc.digest
		if err := c.Create(ctx, restore, client.DryRunAll); !apierrors.IsInvalid(err) {
			t.Fatalf("expected invalid restore %+v: %v", tc, err)
		}
	}
	b := &Backup{ObjectMeta: metav1.ObjectMeta{Name: "one", Namespace: "default"}, Spec: BackupSpec{PolicyRef: "first"}}
	if err := c.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	b.Spec.PolicyRef = "second"
	if err := c.Update(ctx, b); !apierrors.IsInvalid(err) {
		t.Fatalf("mutable operation: %v", err)
	}
}

// TestUpgradeFromV02 uses the original published CRDs and an example from
// the same tag. The separate target keeps normal checks usable in shallow clones.
func TestUpgradeFromV02(t *testing.T) {
	root := os.Getenv("RESTORA_V02_FIXTURES")
	if root == "" {
		t.Skip("run make test-upgrade with the v0.2.0 tag available")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	e := envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join(root, "config/crd/bases")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := e.Start()
	must(err)
	t.Cleanup(func() {
		if err := e.Stop(); err != nil {
			t.Error(err)
		}
	})
	scheme := runtime.NewScheme()
	must(AddToScheme(scheme))
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	must(err)
	data, err := os.ReadFile(filepath.Join(root, "examples/existing-postgres.yaml"))
	must(err)
	var p BackupPolicy
	must(yaml.Unmarshal(data, &p))
	p.Namespace = "default"
	must(c.Create(ctx, &p))
	v := Verification{
		ObjectMeta: metav1.ObjectMeta{Name: "legacy", Namespace: p.Namespace},
		Spec:       VerificationSpec{PolicyRef: Name(p.Name)},
	}
	must(c.Create(ctx, &v))
	v.Status.PolicyUID = string(p.UID)
	v.Status.Phase = "Succeeded"
	now := metav1.Now()
	v.Status.CompletedAt = &now
	must(c.Status().Update(ctx, &v))

	crds, err := envtest.InstallCRDs(cfg, envtest.CRDInstallOptions{
		Paths: []string{"../../config/crd/bases"}, ErrorIfPathMissing: true,
	})
	must(err)
	if len(crds) != 5 {
		t.Fatalf("updated %d CRDs, want 5", len(crds))
	}
	// The API server can briefly keep serving the previous schema.
	var updated BackupPolicy
	for range 30 {
		must(c.Get(ctx, client.ObjectKeyFromObject(&p), &updated))
		updated.Spec.Verification.Objectives = &RecoveryObjectives{MaxVerificationAge: "27h"}
		err = c.Update(ctx, &updated, client.FieldValidation("Strict"))
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	must(err)
	var saved BackupPolicy
	must(c.Get(ctx, client.ObjectKeyFromObject(&p), &saved))
	if saved.UID != p.UID || saved.Spec.Verification == nil || saved.Spec.Verification.Objectives == nil || saved.Spec.Verification.Objectives.MaxVerificationAge != "27h" {
		t.Fatal("policy identity or new objective lost during upgrade")
	}
	var old Verification
	must(c.Get(ctx, client.ObjectKeyFromObject(&v), &old))
	if old.UID != v.UID || old.Status.PolicyUID != string(p.UID) || old.Status.Phase != "Succeeded" || old.Status.RulesDigest != "" {
		t.Fatal("legacy verification was replaced, lost or given a rules digest")
	}
}
