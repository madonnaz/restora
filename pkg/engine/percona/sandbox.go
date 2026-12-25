package percona

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/madonnaz/restora/pkg/engine"
)

var ErrSpace = errors.New("insufficient scratch space")
var errInvalid = errors.New("invalid backup metadata")

const socket = "/var/lib/mysql/verify.sock"

func metadata(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() > 1<<20 {
		return nil, errInvalid
	}
	m := map[string]string{}
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		k, v, ok := strings.Cut(scan.Text(), "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if _, exists := m[k]; exists {
			return nil, errInvalid
		}
		m[k] = strings.TrimSpace(v)
	}
	return m, scan.Err()
}

func compatible(info, cp map[string]string) bool {
	server, _, _ := strings.Cut(info["server_version"], "-")
	return server == "8.0.36" && strings.HasPrefix(info["tool_version"], "8.0.") &&
		info["partial"] == "N" && info["incremental"] == "N" && info["encrypted"] == "N" &&
		info["compressed"] == "compressed" && info["format"] == "xbstream" &&
		cp["backup_type"] == "full-backuped" && cp["from_lsn"] == "0"
}

func command(ctx context.Context, dir, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/usr/sbin:/bin", "HOME=/var/lib/mysql", "TMPDIR=/var/lib/mysql", "LC_ALL=C"}
	return cmd
}

// Only expose a numeric MySQL diagnostic. Raw server logs may contain backup data.
type startupLog struct{ buf bytes.Buffer }

func (w *startupLog) Write(p []byte) (int, error) {
	n := len(p)
	w.buf.Write(p[:min(n, 8192-w.buf.Len())])
	return n, nil
}

var serverCode = regexp.MustCompile(`\[ERROR\] \[MY-([0-9]{6})\]`)

func (w *startupLog) failure() error {
	if matches := serverCode.FindAllSubmatch(w.buf.Bytes(), 5); len(matches) > 0 {
		codes := make([]string, 0, len(matches))
		for _, m := range matches {
			codes = append(codes, string(m[1]))
		}
		return ServerError(strings.Join(codes, "MY"))
	}
	return errors.New("server exited")
}

type ServerError string

func (e ServerError) Error() string { return "MySQL error MY-" + string(e) }

// Start only runs in the offline, unprivileged sandbox after network filtering.
func Start(ctx context.Context, f *os.File, stage *string) (*Sandbox, error) {
	*stage = "ValidatingStream"
	if err := validate(f); err != nil {
		return nil, err
	}
	if _, err := f.Seek(0, 0); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("/var/lib/mysql", "data-")
	if err != nil {
		return nil, err
	}
	*stage = "Extracting"
	extract := command(ctx, dir, "xbstream", "-x", "--decompress")
	extract.Stdin = f
	if err = extract.Run(); err != nil {
		return nil, err
	}
	*stage = "CheckingCompatibility"
	info, err := metadata(filepath.Join(dir, "xtrabackup_info"))
	if err != nil {
		return nil, err
	}
	cp, err := metadata(filepath.Join(dir, "xtrabackup_checkpoints"))
	if err != nil || !compatible(info, cp) {
		return nil, errInvalid
	}
	*stage = "PreparingBackup"
	if err = command(ctx, dir, "xtrabackup", "--no-defaults", "--prepare", "--target-dir="+dir).Run(); err != nil {
		return nil, err
	}
	*stage = "StartingSandbox"
	return startServer(ctx, dir, false)
}

func startServer(ctx context.Context, dir string, logical bool) (*Sandbox, error) {
	cmd := command(ctx, dir, "mysqld", "--no-defaults", "--basedir=/usr", "--lc-messages-dir=/usr/share/mysql", "--character-sets-dir=/usr/share/mysql/charsets", "--datadir="+dir, "--socket="+socket, "--pid-file=/var/lib/mysql/server.pid", "--skip-networking", "--mysqlx=OFF", "--secure-file-priv=NULL", "--skip-log-bin", "--skip-replica-start", "--event-scheduler=DISABLED", "--persisted-globals-load=OFF", "--upgrade=NONE", "--innodb-use-native-aio=OFF", "--innodb-flush-method=fsync", "--tmpdir=/var/lib/mysql")
	if !logical {
		cmd.Args = append(cmd.Args, "--skip-grant-tables", "--super-read-only=ON")
	}
	var log startupLog
	cmd.Stderr = &log
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	s := &Sandbox{checkUser: "root", cmd: cmd, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(s.done) }()
	wait, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-s.done:
			return nil, log.failure()
		case <-wait.Done():
			s.Close()
			return nil, wait.Err()
		case <-tick.C:
			if v, e := s.Check(wait, "SELECT 1"); e == nil && v.Integer != nil && *v.Integer == 1 {
				return s, nil
			}
		}
	}
}

type Sandbox struct {
	checkUser string
	cmd       *exec.Cmd
	done      chan struct{}
}

func (s *Sandbox) Close() {
	_ = s.cmd.Process.Kill()
	<-s.done
}

type limited struct{ buf bytes.Buffer }

func (w *limited) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > 64 {
		return 0, errInvalid
	}
	return w.buf.Write(p)
}

func (s *Sandbox) Check(ctx context.Context, q string) (engine.Scalar, error) {
	q = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(q), ";"))
	if !strings.HasPrefix(strings.ToUpper(q), "SELECT ") || strings.ContainsAny(q, ";\\\x00") {
		return engine.Scalar{}, errInvalid
	}
	cmd := command(ctx, "/var/lib/mysql", "mysql", "--no-defaults", "--protocol=socket", "--socket="+socket, "--user="+s.checkUser, "--local-infile=0", "--batch", "--binary-mode", "--skip-column-names", "--init-command=SET SESSION TRANSACTION READ ONLY")
	cmd.Stdin = strings.NewReader(q + ";\n")
	var out limited
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return engine.Scalar{}, err
	}
	n, err := strconv.ParseInt(strings.TrimSuffix(out.buf.String(), "\n"), 10, 64)
	if err != nil {
		return engine.Scalar{}, errInvalid
	}
	v := engine.Scalar{Integer: &n}
	if n == 0 || n == 1 {
		b := n == 1
		v.Boolean = &b
	}
	return v, nil
}
