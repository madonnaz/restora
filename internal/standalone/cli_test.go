package standalone

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/madonnaz/restora/pkg/checks"
	"github.com/madonnaz/restora/pkg/engine/postgres"
	"github.com/madonnaz/restora/pkg/manifest"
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
		"restore --latest-verified --from s3://bucket/db/ --target-url-env DB_TEST --checks=",
		"restore --latest-verified --from s3://bucket/db/ --target-url-env DB_TEST --policy-uid=",
		"verify --from s3://bucket/archive --postgres-version 17 --sha256=",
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
		{"- name: users\n  tableExists: {table: public.users}\n---\n- name: orders\n  tableExists: {table: public.orders}", false},
		{"- name: size\n  databaseSize: {min: 1024Mi}", true},
		{"- name: size\n  databaseSize: {min: garbage}", false},
		{"- name: users\n  invalid: {}", false},
		{"- name: recent\n  dataFreshness: {relativeTo: BackupTime}", false},
	} {
		if err := os.WriteFile(name, []byte(tc.body), 0600); err != nil {
			t.Fatal(err)
		}
		o, err := parse(base)
		if err == nil && strings.Contains(tc.body, "1024Mi") && o.checks[0].DatabaseSize.Min != "1Gi" {
			t.Fatal(o.checks)
		}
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
		{strings.Replace(success, "{", `{"checksDigest":"wrong",`, 1), nil, 0, false},
		{strings.Replace(success, "{", `{"checksDigest":"`+checks.Digest(nil)+`",`, 1), nil, 0, true},
		{success, nil, 1, false},
		{strings.Replace(success, `"total":0`, `"total":1,"passed":1`, 1), nil, 1, false},
		{success, errDocker, 0, false},
		{"private stderr", errDocker, 0, false},
	} {
		r, b := sandboxResult([]byte(tc.data), tc.err, make([]checks.Check, tc.checks))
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

func TestManagedFailureReceipt(t *testing.T) {
	data, err := os.ReadFile("../../examples/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	m.Artifact.SizeBytes = 3
	m.Artifact.SHA256 = strings.ToUpper(fmt.Sprintf("%x", sha256.Sum256([]byte("abc"))))
	meta, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "testing")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "testing")
	t.Setenv("AWS_CONFIG_FILE", os.DevNull)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", os.DevNull)
	for _, tc := range []struct {
		body  string
		want  error
		stage string
	}{
		{"bad", s3.ErrChecksum, "Downloading"},
		{"abc", errArgs, "StartingSandbox"},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			receipts := make(chan s3.Verification, 2)
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut {
					var v s3.Verification
					if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
						t.Error(err)
					}
					receipts <- v
					return
				}
				body := tc.body
				if strings.HasSuffix(r.URL.Path, "/manifest.json") {
					body = string(meta)
				}
				w.Header().Set("Last-Modified", "Wed, 01 Jan 2020 00:00:00 GMT")
				w.Header().Set("ETag", `"etag"`)
				w.Header().Set("Content-Length", fmt.Sprint(len(body)))
				if r.Method == http.MethodGet {
					fmt.Fprint(w, body)
				}
			}))
			defer srv.Close()
			ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
			store, err := s3.New(t.Context(), s3.Config{Bucket: "test-bucket", Region: "us-east-1", Endpoint: srv.URL, ForcePathStyle: true, CA: ca})
			if err != nil {
				t.Fatal(err)
			}
			e, err := store.Resolve(t.Context(), m.ID+"/manifest.json")
			if err != nil {
				t.Fatal(err)
			}
			o := options{command: "verify", image: "-invalid"}
			if err := o.download(t.Context(), store, e); !errors.Is(err, tc.want) {
				t.Fatalf("download: %v", err)
			}
			if len(receipts) != 1 {
				t.Fatalf("expected one failure receipt, got %d", len(receipts))
			}
			v := <-receipts
			if v.Result.Success || v.Result.Stage != tc.stage || v.SHA256 != m.Artifact.SHA256 {
				t.Fatalf("wrong failure receipt: %+v", v)
			}
		})
	}
}

func TestReadOnlyPreviews(t *testing.T) {
	for _, args := range []string{
		"restore --plan --from s3://backups/managed/ --latest-verified",
		"restore --plan --from s3://backups/db/manifest.json",
		"doctor --from s3://backups/db/manifest.json --deep",
		"doctor --from s3://backups/ --match *.sql.gz --min-age 5m --max-age 24h --format mysqldump --compression gzip --runner-image local",
		"verify --from s3://backups/db.sql --format mysqldump --runner-image local",
	} {
		o, err := parse(strings.Fields(args))
		if err != nil || !o.cfg.ReadOnly {
			t.Fatal(args, err)
		}
	}
	for _, args := range []string{
		"restore --plan --from s3://backups/db/manifest.json --yes",
		"restore --from s3://backups/db/manifest.json",
		"doctor --from s3://backups/db/manifest.json --min-age 1h",
		"doctor --from s3://backups/db/ --match *.sql --min-age 2h --max-age 1h --postgres-version 17",
		"verify --from s3://backups/db.sql --format mysqldump --postgres-version 17 --runner-image local",
		"verify --from s3://backups/db.sql --format mysqldump",
		"verify --from s3://backups/db.sql --format mysqldump --runner-image local --compression zstd",
	} {
		if _, err := parse(strings.Fields(args)); err == nil {
			t.Fatal(args)
		}
	}
}

func TestArchiveMagic(t *testing.T) {
	var h header
	h.Write([]byte("XBS"))
	h.Write([]byte("TCK01ignored"))
	if len(h) != 8 || !(options{format: "xbcloud"}).matches(h) || (options{format: "pg_dump_custom"}).matches(h) {
		t.Fatal(h)
	}
	if (options{format: "mysqldump", compression: "gzip"}).matches(header("SELECT 1")) {
		t.Fatal("plain SQL passed as gzip")
	}
}
