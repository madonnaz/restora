package postgres

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/madonnaz/restora/pkg/checks"
	"github.com/madonnaz/restora/pkg/engine"
	"github.com/madonnaz/restora/pkg/manifest"
)

func TestConnection(t *testing.T) {
	c := Config{URL: "postgresql://user:p%40ss@db:5432/payments?sslmode=verify-full"}
	conn, err := c.connection()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(conn.env, " "), "PGPASSWORD=p@ss") {
		t.Fatal("password encoding")
	}
	c.SSLMode = "disable"
	if _, err := c.connection(); err == nil {
		t.Fatal("accepted conflicting TLS")
	}
	for _, q := range []string{"sslkey=/tmp/key", "service=other", "hostaddr=0.0.0.0", "sslmode=prefer", "sslmode=require&sslmode=disable"} {
		c := Config{URL: "postgres://user:pw@db/pay?" + q}
		if _, err := c.connection(); err == nil {
			t.Fatal(q)
		}
	}
	if _, err := c.StartSandbox(t.Context()); err != ErrIsolationRequired {
		t.Fatal("missing isolation gate")
	}
}

func TestDumpOptions(t *testing.T) {
	args, err := dumpArgs(manifest.Dump{ExcludeTableData: []string{"public.cache_*"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"--compress=zstd:3", "--lock-wait-timeout=30000ms", `--exclude-table-data="public"."cache_"*`} {
		if !strings.Contains(strings.Join(args, " "), expected) {
			t.Fatal(args)
		}
	}
}

// Only fresh Unix-socket clusters created by this test are used. No host
// database, credentials, Docker daemon or network route is needed.
func TestSandboxRoundTrip(t *testing.T) {
	dir := os.Getenv("RESTORA_TEST_PG_BIN")
	if dir == "" {
		t.Skip("set RESTORA_TEST_PG_BIN and RESTORA_TEST_PG_MAJOR for disposable PostgreSQL integration")
	}
	root, err := os.MkdirTemp("/tmp", "pg-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	c := Config{Scratch: root, BinDir: dir, Major: os.Getenv("RESTORA_TEST_PG_MAJOR"), Isolated: true}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	start := func() *sandbox {
		s, err := c.StartSandbox(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := s.Close(context.Background()); err != nil {
				t.Error(err)
			}
		})
		return s.(*sandbox)
	}
	t.Run("restore guard", func(t *testing.T) {
		box := start()
		env := box.env("postgres")
		if got, err := c.query(ctx, env, checkEmpty); err != nil || got != "t" {
			t.Fatalf("fresh target %q %v", got, err)
		}
		if _, err := c.query(ctx, env, "CREATE COLLATION public.custom FROM pg_catalog.\"C\""); err != nil {
			t.Fatal(err)
		}
		if _, err := c.query(ctx, env, claimSQL("one")); err == nil {
			t.Fatal("accepted target with a user collation")
		}
		if _, err := c.query(ctx, env, "DROP COLLATION public.custom"); err != nil {
			t.Fatal(err)
		}
		if _, err := c.query(ctx, env, claimSQL("one")); err != nil {
			t.Fatal(err)
		}
		if _, err := c.query(ctx, env, claimSQL("one")); err == nil {
			t.Fatal("accepted duplicate restore")
		}
	})
	src := start()
	if err = src.Restore(ctx, strings.NewReader("CREATE TABLE public.users (id integer primary key); INSERT INTO users VALUES (1),(2);"), engine.PostgresPlain); err != nil {
		t.Fatal(err)
	}
	t.Run("catalog snapshot", func(t *testing.T) {
		cfg := c
		opts := manifest.Dump{ExcludeTableData: []string{"public.use*"}, ExcludeTables: []string{"public.users"}, ExcludeSchemas: []string{"private"}}
		env := src.env("postgres")
		if _, err := cfg.query(ctx, env, "CREATE SCHEMA private; CREATE TABLE public.userlog (n int)"); err != nil {
			t.Fatal(err)
		}
		d, err := cfg.exportSnapshot(ctx, env, opts)
		if err != nil {
			t.Fatal(err)
		}
		defer cfg.CloseSnapshot()
		if strings.Join(d.Resolved.ExcludedSchemas, ",") != "private" || strings.Join(d.Resolved.ExcludedTables, ",") != "public.users" || strings.Join(d.Resolved.TablesWithoutData, ",") != "public.userlog" {
			t.Fatal(d.Resolved)
		}
		if _, err := cfg.query(ctx, env, "INSERT INTO public.users VALUES (3)"); err != nil {
			t.Fatal(err)
		}
		var old bytes.Buffer
		if err := run(cfg.command(ctx, env, "pg_dump", "-Fc", "-w", "--snapshot="+cfg.snapshot.id), nil, &old, "DumpFailed"); err != nil {
			t.Fatal(err)
		}
		box := start()
		if err := box.Restore(ctx, &old, engine.PostgresCustom); err != nil {
			t.Fatal(err)
		}
		if got, err := box.Check(ctx, "SELECT count(*) FROM users"); err != nil || got.Integer == nil || *got.Integer != 2 {
			t.Fatalf("wrong snapshot %v %v", got, err)
		}
		if _, err := cfg.query(ctx, env, "DELETE FROM users WHERE id=3; DROP TABLE userlog; DROP SCHEMA private"); err != nil {
			t.Fatal(err)
		}
	})
	args, _ := dumpArgs(manifest.Dump{})
	var archive bytes.Buffer
	if err = run(c.command(ctx, src.env("postgres"), "pg_dump", args...), nil, &archive, "DumpFailed"); err != nil {
		t.Fatal(err)
	}
	var plain bytes.Buffer
	if err = run(c.command(ctx, src.env("postgres"), "pg_dump", "-Fp", "-w"), nil, &plain, "DumpFailed"); err != nil {
		t.Fatal(err)
	}
	if err = start().Restore(ctx, &plain, engine.PostgresPlain); err != nil {
		t.Fatal("restore of pg_dump SQL failed", err)
	}
	dst := start()
	if err = dst.Restore(ctx, &archive, engine.PostgresCustom); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"SELECT 1, 2", "SELECT NULL::int", "SELECT '2'::text", "SELECT id FROM users", "DELETE FROM users", "SELECT 1; SELECT 2"} {
		if _, err := dst.Check(ctx, q); err == nil {
			t.Errorf("accepted %q", q)
		}
	}
	n := int64(2)
	if _, err := c.query(ctx, dst.env("postgres"), "CREATE VIEW public.user_view AS SELECT id FROM users; ALTER TABLE users ADD COLUMN touched timestamptz"); err != nil {
		t.Fatal(err)
	}
	extra := checks.Run(ctx, dst, []checks.Check{
		{Name: "id", ColumnExists: &checks.Column{Table: "public.users", Column: "id"}},
		{Name: "view", ColumnExists: &checks.Column{Table: "public.user_view", Column: "id"}},
		{Name: "null", DataFreshness: &checks.Freshness{Table: "public.users", Column: "touched", RelativeTo: "VerificationTime", MaxAge: "1h"}},
	}, checks.Options{})
	if extra.Summary.Passed != 1 || extra.Results[1].Reason != "ColumnNotFound" || extra.Results[2].Reason != "DataTooOld" {
		t.Fatal(extra)
	}
	report := checks.Run(ctx, dst, []checks.Check{
		{Name: "exists", TableExists: &checks.Table{Table: "public.users"}},
		{Name: "count", RowCount: &checks.RowCount{Table: "public.users", Min: &n}},
		{Name: "sql", SQL: &checks.SQL{Query: "SELECT count(*) FROM users", Expect: checks.Expectation{Eq: &n}}},
	}, checks.Options{})
	if report.Summary.Passed != 3 {
		t.Fatal(report)
	}
	stats, err := checks.Statistics(ctx, dst)
	if err != nil || stats.Tables != 1 || stats.DatabaseSizeBytes == 0 {
		t.Fatal(stats, err)
	}
}

func TestCompressionLimits(t *testing.T) {
	for algorithm, level := range map[string]int{"none": 0, "gzip": 10, "lz4": 13, "zstd": 23} {
		if _, err := NormalizeDump(manifest.Dump{Compression: manifest.Compression{Algorithm: algorithm, Level: &level}}); err == nil {
			t.Errorf("%s level %d accepted", algorithm, level)
		}
	}
}

func TestRestrictedDumpCompleteness(t *testing.T) {
	const header = "--\n-- PostgreSQL database dump\n--\n\n\\restrict abc123\n"
	const body = "SELECT 1;\n"
	const footer = "\\unrestrict abc123\n\n"
	read := func(src io.Reader) (string, error) {
		r, err := restrictPlain(src)
		if err != nil {
			return "", err
		}
		data, err := io.ReadAll(r)
		return string(data), err
	}
	for _, input := range []string{body, header + body + footer, strings.ReplaceAll(header+body+footer, "\n", "\r\n")} {
		got, err := read(strings.NewReader(input))
		if err != nil || !strings.HasPrefix(got, "\\restrict ") || !strings.Contains(got, "SELECT 1;") || strings.Contains(got, "abc123") {
			t.Fatalf("valid dump: %q, %v", got, err)
		}
	}
	for _, input := range []string{"", "  \n", header + body, header + body + "\\unrestrict other\n", header + strings.Repeat("x", 9000) + "\\unrestrict abc123\n"} {
		if _, err := read(strings.NewReader(input)); err == nil {
			t.Error("accepted incomplete dump")
		}
	}
	for _, input := range []string{body, header + strings.Repeat(body, 100) + footer} {
		if _, err := read(io.MultiReader(strings.NewReader(input), iotest.ErrReader(io.ErrUnexpectedEOF))); err == nil {
			t.Error("ignored stream failure")
		}
	}
}

func TestInspectRejectsDifferentStartOffset(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "archive")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err = f.WriteString("prefix"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err = os.WriteFile(dir+"/pg_restore", []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{BinDir: dir}
	if err = cfg.inspectArchive(t.Context(), f); err == nil {
		t.Fatal("inspected only the suffix")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if err = cfg.inspectArchive(t.Context(), f); err != nil {
		t.Fatal(err)
	}
}

func TestSanitizedDiagnostics(t *testing.T) {
	if message := os.Getenv("RESTORA_DIAGNOSTIC_FIXTURE"); message != "" {
		_, _ = os.Stderr.WriteString(message)
		os.Exit(1)
	}
	for message, want := range map[string]string{
		`ERROR: extension "private_name" is not available`: "MissingExtension",
		`ERROR: role "private_name" does not exist`:        "MissingRole",
		`ERROR: permission denied for table private_name`:  "PermissionDenied",
		`unexpected error: private_name`:                   "RestoreFailed",
	} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSanitizedDiagnostics$")
		cmd.Env = append(os.Environ(), "RESTORA_DIAGNOSTIC_FIXTURE="+message)
		if got := Reason(run(cmd, nil, nil, "RestoreFailed")); got != want {
			t.Errorf("%s != %s", got, want)
		}
	}
}
