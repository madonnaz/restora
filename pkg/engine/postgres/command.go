// Package postgres runs PostgreSQL tools without a shell or inherited credentials.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/madonnaz/restora/pkg/engine"
	"github.com/madonnaz/restora/pkg/manifest"
)

type Config struct {
	RestoreProgress                        io.Writer
	snapshot                               *exportedSnapshot
	URL, SourceURL, Major, OperationUID    string
	BinDir, Scratch                        string
	SSLMode, CACert, ClientCert, ClientKey string
	ConnectTimeout                         time.Duration
	Dump                                   manifest.Dump
	// Isolated must only be set by the launcher in an offline, credential-free runner.
	Isolated bool
}

var _ engine.Engine = Config{}

type failure string

func (e failure) Error() string { return string(e) }

const (
	ErrOutcomeUnknown    failure = "OutcomeUnknown"
	ErrTargetNotEmpty    failure = "TargetNotEmpty"
	ErrVersionMismatch   failure = "VersionMismatch"
	ErrIsolationRequired failure = "IsolationRequired"
	invalid              failure = "InvalidConfiguration"
)

func Reason(err error) string {
	if err == nil {
		return ""
	}
	var f failure
	switch {
	case errors.As(err, &f):
		return f.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "DeadlineExceeded"
	case errors.Is(err, context.Canceled):
		return "Cancelled"
	}
	return "PostgresFailed"
}

func (c Config) command(ctx context.Context, env []string, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, filepath.Join(c.BinDir, name), args...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "PGCLIENTENCODING=UTF8", "PGAPPNAME=restora", "PGPASSFILE=/dev/null", "PGGSSENCMODE=disable"}, env...)
	return cmd
}

type connection struct {
	env                  []string
	host, port, database string
}

func (c Config) connection() (connection, error) {
	var empty connection
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" || u.User.Username() == "" || u.Fragment != "" || strings.ContainsAny(u.Hostname(), ",/") {
		return empty, invalid
	}
	db := strings.TrimPrefix(u.Path, "/")
	if db == "" || strings.ContainsAny(db, "/=") {
		return empty, invalid
	}
	port := u.Port()
	if port == "" {
		port = "5432"
	}
	n, e := strconv.ParseUint(port, 10, 16)
	if e != nil || n == 0 {
		return empty, invalid
	}
	port = strconv.FormatUint(n, 10)
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return empty, invalid
	}
	for k, v := range q {
		if len(v) != 1 || (k != "sslmode" && k != "connect_timeout") {
			return empty, invalid
		}
	}
	if mode := q.Get("sslmode"); q.Has("sslmode") {
		if mode == "" {
			return empty, invalid
		}
		if c.SSLMode != "" && c.SSLMode != mode {
			return empty, invalid
		}
		c.SSLMode = mode
	}
	if c.SSLMode == "" {
		c.SSLMode = "disable"
	}
	switch c.SSLMode {
	case "disable", "require", "verify-ca", "verify-full":
	default:
		return empty, invalid
	}
	if c.ConnectTimeout == 0 {
		c.ConnectTimeout = 10 * time.Second
	}
	if q.Has("connect_timeout") {
		n, e := strconv.ParseUint(q.Get("connect_timeout"), 10, 31)
		if e != nil {
			return empty, invalid
		}
		c.ConnectTimeout = time.Duration(n) * time.Second
	}
	if c.ConnectTimeout <= 0 || (c.ClientCert == "") != (c.ClientKey == "") || (c.SSLMode == "disable" && (c.ClientCert != "" || c.CACert != "")) {
		return empty, invalid
	}
	pass, _ := u.User.Password()
	env := []string{"PGDATABASE=" + db, "PGHOST=" + u.Hostname(), "PGUSER=" + u.User.Username(), "PGPASSWORD=" + pass, "PGPORT=" + port, "PGSSLMODE=" + c.SSLMode, "PGCONNECT_TIMEOUT=" + strconv.Itoa(int((c.ConnectTimeout-1)/time.Second)+1)}
	if c.CACert != "" {
		env = append(env, "PGSSLROOTCERT="+c.CACert)
	} else if c.SSLMode == "verify-ca" || c.SSLMode == "verify-full" {
		env = append(env, "PGSSLROOTCERT=/etc/ssl/certs/ca-certificates.crt")
	}
	if c.ClientCert != "" {
		env = append(env, "PGSSLCERT="+c.ClientCert, "PGSSLKEY="+c.ClientKey)
	}
	return connection{env, strings.ToLower(u.Hostname()), port, db}, nil
}

// Keep diagnostics bounded and never expose subprocess output in errors.
type bounded struct{ b strings.Builder }

func (w *bounded) Write(p []byte) (int, error) {
	if n := 8192 - w.b.Len(); n > 0 {
		w.b.Write(p[:min(n, len(p))])
	}
	return len(p), nil
}
func run(cmd *exec.Cmd, src io.Reader, dst io.Writer, reason failure) error {
	var stderr bounded
	cmd.Stdin, cmd.Stdout, cmd.Stderr = src, dst, &stderr
	if err := cmd.Run(); err != nil {
		text := stderr.b.String()
		switch {
		case strings.Contains(text, "extension ") && (strings.Contains(text, "is not available") || strings.Contains(text, "control file") || strings.Contains(text, "does not exist")):
			return failure("MissingExtension")
		case strings.Contains(text, "role ") && strings.Contains(text, "does not exist"):
			return failure("MissingRole")
		case strings.Contains(text, "permission denied"):
			return failure("PermissionDenied")
		case strings.Contains(text, "No space left on device"):
			return failure("ScratchSpaceExceeded")
		case strings.Contains(text, "password authentication failed"):
			return failure("AuthenticationFailed")
		case strings.Contains(text, "statement timeout") && reason == "DumpFailed":
			return failure("LockTimeout")
		case strings.Contains(text, "Connection refused"), strings.Contains(text, "timeout expired"):
			return failure("ConnectionFailed")
		default:
			return reason
		}
	}
	return nil
}
func (c Config) query(ctx context.Context, env []string, sql string) (string, error) {
	var out bounded
	cmd := c.command(ctx, env, "psql", "-X", "-qAtw", "-v", "ON_ERROR_STOP=1", "-c", sql)
	if err := run(cmd, nil, &out, "QueryFailed"); err != nil {
		return "", err
	}
	if out.b.Len() >= 8192 {
		return "", failure("InvalidResult")
	}
	return strings.TrimSuffix(out.b.String(), "\n"), nil
}

var versionPattern = regexp.MustCompile("^[0-9]+[.][0-9]+")

func (c Config) Discover(ctx context.Context) (manifest.Database, error) {
	var db manifest.Database
	conn, err := c.connection()
	if err != nil {
		return db, err
	}
	data, err := c.query(ctx, conn.env, "SELECT json_build_object('engine','postgres','version',current_setting('server_version'),'name',current_database())")
	if err != nil {
		return db, err
	}
	if json.Unmarshal([]byte(data), &db) != nil || db.Name != conn.database {
		return manifest.Database{}, failure("DiscoveryFailed")
	}
	db.Version = versionPattern.FindString(db.Version)
	major, _, _ := strings.Cut(db.Version, ".")
	switch major {
	case "16", "17", "18":
	default:
		return db, failure("UnsupportedPostgresVersion")
	}
	if c.Major != "" && c.Major != major {
		return db, ErrVersionMismatch
	}
	return db, nil
}

func (c Config) checkBinary(ctx context.Context, name, version string) error {
	var out bounded
	if err := run(c.command(ctx, nil, name, "--version"), nil, &out, "ToolUnavailable"); err != nil {
		return err
	}
	major, _, _ := strings.Cut(version, ".")
	if !strings.Contains(out.b.String(), "(PostgreSQL) "+major+".") {
		return ErrVersionMismatch
	}
	return nil
}
