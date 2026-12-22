package postgres

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/madonnaz/restora/pkg/engine"
)

type sandbox struct {
	config Config
	root   string
	reader string
	admin  string
}

func (s *sandbox) env(user string) []string {
	return []string{"PGDATABASE=postgres", "PGHOST=" + s.root, "PGUSER=" + user, "PGSSLMODE=disable"}
}
func (s *sandbox) ctl(ctx context.Context, args ...string) error {
	return run(s.config.command(ctx, nil, "pg_ctl", append([]string{"-D", filepath.Join(s.root, "data"), "-w"}, args...)...), nil, nil, "SandboxControlFailed")
}

func (c Config) StartSandbox(ctx context.Context) (engine.Sandbox, error) {
	if !c.Isolated || c.URL != "" || c.SourceURL != "" || os.Geteuid() == 0 {
		return nil, ErrIsolationRequired
	}
	switch c.Major {
	case "16", "17", "18":
	default:
		return nil, invalid
	}
	if err := c.checkBinary(ctx, "postgres", c.Major); err != nil {
		return nil, err
	}
	root, err := os.MkdirTemp(c.Scratch, "pg-")
	if err != nil {
		return nil, failure("ScratchUnavailable")
	}
	s := &sandbox{config: c, root: root, admin: "restora_admin_" + strings.ToLower(rand.Text())}
	started := false
	defer func() {
		if !started {
			cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = s.Close(cleanup)
		}
	}()
	if !filepath.IsAbs(root) || strings.ContainsAny(root, "\r\n,'\\") {
		return nil, invalid
	}
	data := filepath.Join(root, "data")
	if err = run(c.command(ctx, nil, "initdb", "-D", data, "-U", s.admin, "--encoding=UTF8", "--locale=C", "--auth-local=trust", "--auth-host=reject", "--no-sync"), nil, nil, "InitDBFailed"); err != nil {
		return nil, err
	}
	cfg := "listen_addresses=''\nunix_socket_directories='" + root + "'\nunix_socket_permissions=0700\n"
	if err = os.WriteFile(filepath.Join(data, "postgresql.auto.conf"), []byte(cfg), 0600); err != nil {
		return nil, failure("ScratchUnavailable")
	}
	if err = s.ctl(ctx, "start", "-l", filepath.Join(root, "server.log")); err != nil {
		return nil, err
	}
	// Even an isolated dump must never run as a database superuser.
	if _, err = c.query(ctx, s.env(s.admin), "CREATE ROLE postgres LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION; ALTER DATABASE postgres OWNER TO postgres"); err != nil {
		return nil, failure("SandboxRoleFailed")
	}
	started = true
	return s, nil
}

func (s *sandbox) Restore(ctx context.Context, src io.Reader, format engine.Format) error {
	if s.reader != "" || src == nil {
		return invalid
	}
	env := s.env("postgres")
	var err error
	switch format {
	case engine.PostgresCustom:
		err = s.config.restoreCustom(ctx, env, src)
	case engine.PostgresPlain:
		// The caller must enforce the sandbox's network, mount and process isolation.
		plain, e := restrictPlain(src)
		if e != nil {
			return e
		}
		err = run(s.config.command(ctx, env, "psql", "-X", "-q", "-w", "-v", "ON_ERROR_STOP=1", "-f", "-"), plain, nil, "RestoreFailed")
	default:
		return invalid
	}
	if err != nil {
		return err
	}
	var random [12]byte
	rand.Read(random[:])
	user := "restora_" + hex.EncodeToString(random[:])
	if _, err = s.config.query(ctx, s.env(s.admin), "CREATE ROLE "+user+" LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION; GRANT pg_read_all_data TO "+user); err != nil {
		return failure("CheckRoleFailed")
	}
	s.reader = user
	return nil
}

// A scalar subquery enforces one column and at most one row. The explicit
// type tag distinguishes integers and booleans from text that looks similar.
func (s *sandbox) Check(ctx context.Context, query string) (engine.Scalar, error) {
	var result engine.Scalar
	q := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(query), ";"))
	if s.reader == "" || q == "" || strings.ContainsAny(q, ";\x00") {
		return result, invalid
	}
	timeout := 30 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		timeout = time.Until(deadline)
	}
	if timeout <= 0 {
		return result, failure("CheckTimeout")
	}
	sql := "BEGIN READ ONLY; SET LOCAL statement_timeout=" + strconv.FormatInt(max(timeout.Milliseconds(), 1), 10) + "; SET LOCAL TIME ZONE 'UTC'; WITH value AS MATERIALIZED (" + q + "\n) SELECT pg_catalog.pg_typeof((TABLE value))::text || ':' || (TABLE value)::text; ROLLBACK"
	data, err := s.config.query(ctx, s.env(s.reader), sql)
	if ctx.Err() != nil {
		return result, failure("CheckTimeout")
	}
	if err != nil {
		return result, err
	}
	kind, raw, _ := strings.Cut(data, ":")
	switch kind {
	case "boolean":
		if raw != "true" && raw != "false" {
			return result, failure("InvalidResult")
		}
		b := raw == "true"
		result.Boolean = &b
	case "smallint", "integer", "bigint":
		n, e := strconv.ParseInt(raw, 10, 64)
		if e != nil {
			return result, failure("InvalidResult")
		}
		result.Integer = &n
	default:
		return result, failure("InvalidResult")
	}
	return result, nil
}

func (s *sandbox) Close(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(s.root, "data", "postmaster.pid")); !os.IsNotExist(err) {
		if err := s.ctl(ctx, "stop", "-m", "immediate"); err != nil {
			return failure("CleanupPending")
		}
	}
	if err := os.RemoveAll(s.root); err != nil {
		return failure("CleanupPending")
	}
	return nil
}

// Restrict psql metacommands before any input is processed. Recent pg_dump
// writes its own restrict/unrestrict pair, so remove only the conventional
// wrapper from the header and its matching footer. The new key is never
// derived from input. Clients lacking restricted mode fail closed.
func restrictPlain(src io.Reader) (io.Reader, error) {
	r := bufio.NewReaderSize(src, 8192)
	open := strings.NewReader("\\restrict " + rand.Text() + "\n")
	// Peek can consume an underlying error, including a failed checksum.
	head, err := r.Peek(512)
	if (err == io.EOF && len(bytes.TrimSpace(head)) == 0) || (err != nil && err != io.EOF) {
		return nil, failure("ArchiveInvalid")
	}
	for _, nl := range []string{"\n", "\r\n"} {
		header := "--" + nl + "-- PostgreSQL database dump" + nl + "--" + nl + nl + "\\restrict "
		if !bytes.HasPrefix(head, []byte(header)) {
			continue
		}
		end := bytes.IndexByte(head[len(header):], '\n')
		if end <= 0 {
			return nil, failure("ArchiveInvalid")
		}
		original := string(head[len(header) : len(header)+end])
		_, _ = r.Discard(len(header) + end + 1)
		return io.MultiReader(open, &plainBody{r: r, footer: "\\unrestrict " + original + "\n"}), nil
	}
	return io.MultiReader(open, r), nil
}

type plainBody struct {
	r            *bufio.Reader
	footer       string
	continuation bool
	buffered     []byte
	err          error
}

func (b *plainBody) Read(p []byte) (int, error) {
	for len(b.buffered) == 0 && b.err == nil {
		line, err := b.r.ReadSlice('\n')
		if !b.continuation && string(line) == b.footer {
			// A wrapped dump is complete only with the matching final footer.
			// Never strip a matching line from the middle of COPY data.
			// Peek can invalidate the slice returned by ReadSlice.
			line = []byte(b.footer)
			tail, e := b.r.Peek(3)
			if e != nil && e != io.EOF {
				return 0, e
			}
			if e == io.EOF && (len(tail) == 0 || string(tail) == "\n" || string(tail) == "\r\n") {
				b.err = io.EOF
				break
			}
		}
		b.continuation = err == bufio.ErrBufferFull
		b.buffered = line
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		if !b.continuation {
			b.err = err
		}
	}
	n := copy(p, b.buffered)
	b.buffered = b.buffered[n:]
	if len(b.buffered) > 0 {
		return n, nil
	}
	return n, b.err
}
