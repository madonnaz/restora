package standalone

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/madonnaz/restora/pkg/engine/postgres"
	"github.com/madonnaz/restora/pkg/storage/s3"
)

func TestParse(t *testing.T) {
	t.Setenv("DB_TEST", "private-value")
	for _, line := range []string{
		"list --from s3://bucket/",
		"inspect --from s3://bucket/x/manifest.json",
		"verify --from s3://bucket/legacy.sql.gz --format pg_dump_plain --compression gzip --postgres-version 17",
		"restore --latest-verified --from s3://bucket/db/ --target-url-env DB_TEST",
		"backup --source-url-env DB_TEST --to s3://bucket/prefix/",
	} {
		if _, err := parse(strings.Fields(line)); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}
	for _, line := range []string{
		"backup --source-url-env MISSING --to s3://bucket/db/",
		"verify --from s3://bucket/archive",
		"verify --from s3://bucket/archive --postgres-version 13",
		"verify --from s3://bucket/archive --postgres-version 17 --compression gzip",
		"restore --from s3://bucket/external.dump --postgres-version 17 --target-url-env DB_TEST --yes",
		"restore --from s3://bucket/ --target-url-env DB_TEST",
		"list --from s3://bucket/foo/../",
		"verify --from s3://bucket/archive --postgres-version 17 --version-id null",
		"restore --from s3://bucket/external.dump --postgres-version 17 --target-url-env DB_TEST --policy-uid foreign --sha256 " + strings.Repeat("a", 64),
	} {
		if _, err := parse(strings.Fields(line)); err == nil {
			t.Errorf("accepted %q", line)
		}
	}
}
func TestOfflineContainer(t *testing.T) {
	o := options{major: "17", format: "pg_dump_custom", sourceEnv: "SECRET_KEY"}
	args := o.dockerArgs("test", "/tmp/input")
	for _, flag := range []string{"--read-only", "--cap-drop", "ALL", "--network", "none", "no-new-privileges", "type=bind,src=/tmp/input,dst=/input/backup,readonly", "sandbox"} {
		if !slices.Contains(args, flag) {
			t.Errorf("missing %s", flag)
		}
	}
	if strings.Contains(strings.Join(args, " "), "SECRET_KEY") {
		t.Error("credential leak")
	}
}
func TestExitCodes(t *testing.T) {
	for i, err := range []error{errDocker, errArgs, errChecks, context.DeadlineExceeded, postgres.ErrOutcomeUnknown, s3.ErrNoVerifiedBackup} {
		if n, _ := failure(t.Context(), err); n != i+1 {
			t.Errorf("%v: %d", err, n)
		}
	}
}

func TestChecks(t *testing.T) {
	name := t.TempDir() + "/checks.yaml"
	base := []string{"verify", "--from", "s3://bucket/external.dump", "--postgres-version", "17", "--checks", name}
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{"- name: users\n  tableExists: {table: public.users}", true},
		{"- name: users\n  invalid: {}", false},
		{"- name: recent\n  dataFreshness: {relativeTo: BackupTime}", false},
	} {
		if err := os.WriteFile(name, []byte(tc.body), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := parse(base)
		if (err == nil) != tc.valid {
			t.Fatal(tc.body, err)
		}
	}
}

func TestSandboxResult(t *testing.T) {
	success := `{"version":1,"operation":"verify","stage":"Checking","success":true,"summary":{"total":0}}`
	for _, tc := range []struct {
		data   string
		err    error
		checks int
		valid  bool
	}{
		{success, nil, 0, true},
		{success, nil, 1, false},
		{success, errDocker, 0, false},
		{"private stderr", errDocker, 0, false},
	} {
		r, b := sandboxResult([]byte(tc.data), tc.err, tc.checks)
		if r.Success != tc.valid || strings.Contains(string(b), "private stderr") || r.Validate() != nil {
			t.Errorf("%+v => %s", tc, b)
		}
	}
}

func TestPerconaVerification(t *testing.T) {
	for _, format := range []string{"xbcloud", "xbstream"} {
		key := "full_backup"
		if format == "xbcloud" {
			key = "full.md5"
		}
		args := []string{"verify", "--from", "s3://bucket/" + key, "--format", format, "--runner-image", "test:dev"}
		o, err := parse(args)
		if err != nil || !o.cfg.ReadOnly {
			t.Fatal(format, err)
		}
		cmd := strings.Join(o.dockerArgs("test", "/tmp/test"), " ")
		for _, required := range []string{"--network none", "--user 1001:1001", "--read-only", "--cap-drop ALL", "type=volume,dst=/var/lib/mysql", "dst=/input/backup,readonly"} {
			if !strings.Contains(cmd, required) {
				t.Fatal(required)
			}
		}
		for _, extra := range [][]string{{"--postgres-version", "17"}, {"--compression", "gzip"}} {
			if _, err := parse(append(args, extra...)); err == nil {
				t.Fatal(extra)
			}
		}
	}
	if _, err := parse(strings.Fields("verify --from s3://bucket/chunk --format xbcloud --runner-image test:dev")); err == nil {
		t.Fatal("chunk accepted as inventory")
	}
}
