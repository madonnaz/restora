// Package standalone provides the Kubernetes-independent CLI commands.
package standalone

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/madonnaz/restora/internal/version"
	"io"
	"net/url"
	"os"
	"path"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/madonnaz/restora/pkg/checks"
	"github.com/madonnaz/restora/pkg/engine"
	"github.com/madonnaz/restora/pkg/engine/postgres"
	"github.com/madonnaz/restora/pkg/manifest"
	"github.com/madonnaz/restora/pkg/storage/s3"
	"sigs.k8s.io/yaml"
)

var (
	errArgs     = errors.New("InvalidConfiguration")
	errChecks   = errors.New("CheckFailed")
	errDeclined = errors.New("RestoreCancelled")
	errDocker   = errors.New("SandboxFailed")
)

type options struct {
	command, uri, key, sourceEnv, targetEnv string
	policyUID, major, checksum, version     string
	format, compression, output, image, ca  string
	latest, yes                             bool
	timeout                                 time.Duration
	verificationStarted                     time.Time
	cfg                                     s3.Config
	checks                                  []checks.Check
}

func parse(args []string) (o options, err error) {
	if len(args) == 0 {
		return o, errArgs
	}
	var checkFile string
	o.command = args[0]
	f := flag.NewFlagSet(o.command, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.StringVar(&o.output, "output", "table", "table or json")
	defaultTimeout := time.Hour
	if o.command == "verify" {
		defaultTimeout = 30 * time.Minute
	}
	f.DurationVar(&o.timeout, "timeout", defaultTimeout, "operation timeout")
	f.StringVar(&o.cfg.Region, "region", "", "AWS region")
	f.StringVar(&o.cfg.Endpoint, "endpoint", "", "S3 HTTPS endpoint")
	f.BoolVar(&o.cfg.ForcePathStyle, "force-path-style", false, "use S3 path style")
	f.StringVar(&o.ca, "ca", "", "S3 CA file")
	if o.command == "backup" {
		f.StringVar(&o.uri, "to", "", "S3 prefix")
		f.StringVar(&o.sourceEnv, "source-url-env", "", "source URL environment variable")
	} else {
		f.StringVar(&o.uri, "from", "", "S3 URI")
	}
	switch o.command {
	case "backup", "list", "restore":
		f.StringVar(&o.policyUID, "policy-uid", "", "catalog policy UID")
	case "inspect", "verify":
	default:
		return o, errArgs
	}
	if o.command == "verify" || o.command == "restore" {
		f.StringVar(&o.major, "postgres-version", "", "external PostgreSQL major version")
		f.StringVar(&o.checksum, "sha256", "", "external SHA-256")
		f.StringVar(&o.version, "version-id", "", "S3 version ID")
	}
	if o.command == "restore" {
		f.BoolVar(&o.latest, "latest-verified", false, "select latest verified backup")
		f.BoolVar(&o.yes, "yes", false, "confirm restore")
		f.StringVar(&o.targetEnv, "target-url-env", "", "target URL environment variable")
	}
	if o.command == "verify" {
		f.StringVar(&checkFile, "checks", "", "YAML list of verification checks")
		f.StringVar(&o.image, "runner-image", "", "sandbox image")
		f.StringVar(&o.format, "format", "", "pg_dump_custom, pg_dump_plain, xbstream or xbcloud")
		f.StringVar(&o.compression, "compression", "", "gzip for external plain SQL")
	}
	if f.Parse(args[1:]) != nil || f.NArg() != 0 || o.timeout <= 0 || (o.output != "json" && o.output != "table") {
		return o, errArgs
	}
	o.cfg.Bucket, o.key, err = s3.ParseURI(o.uri)
	if err != nil {
		return o, errArgs
	}
	if o.command == "backup" || o.command == "list" || o.latest {
		o.cfg.Prefix = o.key
		o.key = ""
	} else if o.key == "" || strings.HasSuffix(o.key, "/") {
		return o, errArgs
	}
	if o.command == "backup" && os.Getenv(o.sourceEnv) == "" || o.command == "restore" && os.Getenv(o.targetEnv) == "" {
		return o, errArgs
	}
	isManifest := path.Base(o.key) == "manifest.json"
	if o.command == "inspect" && !isManifest {
		return o, errArgs
	}
	if o.policyUID != "" && o.command == "restore" && !o.latest && !isManifest {
		return o, errArgs
	}
	if o.command == "verify" || o.command == "restore" {
		if o.version == "null" {
			return o, errArgs
		}
		if o.latest || isManifest {
			if o.major != "" || o.checksum != "" || o.version != "" || o.format != "" || o.compression != "" {
				return o, errArgs
			}
		} else {
			if o.percona() {
				if o.major != "" || o.compression != "" || o.image == "" || (o.format == "xbcloud" && !strings.HasSuffix(o.key, ".md5")) {
					return o, errArgs
				}
			} else if o.major != "16" && o.major != "17" && o.major != "18" {
				return o, errArgs
			}
			if o.checksum != "" || o.command == "restore" {
				b, e := hex.DecodeString(o.checksum)
				if e != nil || len(b) != 32 {
					return o, errArgs
				}
			}
			if o.format == "" {
				o.format = "pg_dump_custom"
			}
			if !o.percona() && o.format != "pg_dump_custom" && o.format != "pg_dump_plain" || o.compression != "" && (o.format != "pg_dump_plain" || o.compression != "gzip") {
				return o, errArgs
			}
		}
	}
	if checkFile != "" {
		b, err := os.ReadFile(checkFile)
		if err != nil || yaml.UnmarshalStrict(b, &o.checks) != nil || len(o.checks) == 0 || len(o.checks) > 1024 {
			return o, errArgs
		}
		names := map[string]bool{}
		for _, c := range o.checks {
			if names[c.Name] || c.Name == "" || c.Severity != "" && c.Severity != "Error" && c.Severity != "Warning" {
				return o, errArgs
			}
			names[c.Name] = true
			count := 0
			for _, set := range []bool{c.TableExists != nil, c.ColumnExists != nil, c.SchemaExists != nil, c.DatabaseSize != nil, c.RowCount != nil, c.SQL != nil, c.DataFreshness != nil} {
				if set {
					count++
				}
			}
			if o.percona() && c.SQL == nil || count != 1 || c.DataFreshness != nil && !isManifest && c.DataFreshness.RelativeTo != "VerificationTime" {
				return o, errArgs
			}
		}
	}
	o.cfg.ReadOnly = o.command != "backup" && !(o.command == "verify" && isManifest)
	return o, nil
}

// Execute accepts a command as args[0]. Do not surface arbitrary SDK,
// subprocess or connection errors, which may contain secrets.
func Execute(ctx context.Context, args []string) int {
	o, err := parse(args)
	if err == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.timeout)
		defer cancel()
		err = o.run(ctx)
	}
	if err == nil {
		return 0
	}
	code, reason := failure(ctx, err)
	if o.output == "json" {
		_ = json.NewEncoder(os.Stderr).Encode(map[string]any{"code": code, "reason": reason})
	} else {
		fmt.Fprintln(os.Stderr, reason)
	}
	return code
}

func failure(ctx context.Context, err error) (int, string) {
	switch {
	case errors.Is(err, postgres.ErrOutcomeUnknown):
		return 5, "OutcomeUnknown"
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return 4, "DeadlineExceeded"
	case errors.Is(err, s3.ErrNotFound), errors.Is(err, s3.ErrNoVerifiedBackup):
		return 6, "NoMatchingArtifact"
	case errors.Is(err, s3.ErrAmbiguousPolicy):
		return 2, "PolicyUIDRequired"
	case errors.Is(err, manifest.ErrUnsupportedVersion):
		return 1, manifest.ErrUnsupportedVersion.Error()
	case errors.Is(err, s3.ErrVersionRequired):
		return 2, "VersionRequired"
	case errors.Is(err, s3.ErrChanged):
		return 1, "ArtifactChanged"
	case errors.Is(err, errArgs):
		return 2, "InvalidConfiguration"
	case errors.Is(err, errChecks):
		return 3, "CheckFailed"
	case errors.Is(err, s3.ErrChecksum):
		return 1, "ChecksumMismatch"
	case errors.Is(err, errDocker):
		return 1, "SandboxFailed"
	case errors.Is(err, errDeclined):
		return 1, "RestoreCancelled"
	}
	if reason := postgres.Reason(err); reason != "PostgresFailed" {
		return 1, reason
	}
	return 1, "OperationFailed"
}

func (o options) run(ctx context.Context) error {
	o.verificationStarted = time.Now().UTC()
	if o.ca != "" {
		data, err := os.ReadFile(o.ca)
		if err != nil {
			return errArgs
		}
		o.cfg.CA = data
	}
	store, err := s3.New(ctx, o.cfg)
	if err != nil {
		return errArgs
	}
	switch o.command {
	case "list":
		entries, err := store.List(ctx, o.policyUID)
		if err != nil {
			return err
		}
		return o.printEntries(store, entries)
	case "inspect":
		e, err := store.Inspect(ctx, o.key)
		if err != nil {
			return err
		}
		return o.printEntries(store, []s3.Entry{e})
	case "backup":
		return o.backup(ctx, store)
	}
	var e s3.Entry
	switch {
	case o.latest:
		e, err = store.LatestVerified(ctx, o.policyUID)
	case path.Base(o.key) == "manifest.json":
		e, err = store.Resolve(ctx, o.key)
	default:
		e.Object, err = store.External(ctx, o.key, o.version)
		e.Object.SHA256 = o.checksum

	}
	if err != nil {
		return err
	}
	if e.Key != "" {
		if o.policyUID != "" && e.Manifest.PolicyUID != o.policyUID {
			return s3.ErrNotFound
		}
		o.major, _, _ = strings.Cut(e.Manifest.Database.Version, ".")
		o.format = e.Manifest.Artifact.Format
	}
	return o.download(ctx, store, e)
}

func (o options) printEntries(store *s3.Store, entries []s3.Entry) error {
	if o.output == "json" {
		return json.NewEncoder(os.Stdout).Encode(entries)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tPOLICY UID\tCREATED\tSCOPE\tBYTES\tVERIFIED\tMANIFEST")
	for _, e := range entries {
		state := "unknown"
		if e.Latest != nil {
			state = fmt.Sprint(e.Latest.Result.Success)
		}
		m := e.Manifest
		fmt.Fprintf(w, "%q\t%q\t%s\t%s\t%d\t%s\t%s\n", m.ID, m.PolicyUID, m.CreatedAt.Format(time.RFC3339), m.Dump.Scope, e.Object.Size, state, store.URI(e.Key))
	}
	return w.Flush()
}

func (o options) backup(ctx context.Context, s *s3.Store) error {
	c := postgres.Config{URL: os.Getenv(o.sourceEnv)}
	db, err := c.Discover(ctx)
	if err != nil {
		return err
	}
	c.Major, _, _ = strings.Cut(db.Version, ".")
	c.Dump, err = postgres.NormalizeDump(manifest.Dump{})
	if err != nil {
		return err
	}
	if o.policyUID == "" {
		sum := sha256.Sum256([]byte(s.URI("") + "\x00" + db.Name))
		o.policyUID = fmt.Sprintf("standalone-%x", sum[:12])
	}
	now := time.Now().UTC()
	uid := rand.Text()
	m := manifest.Manifest{BackupUID: uid, ID: now.Format("150405-") + uid, PolicyUID: o.policyUID, Policy: "standalone", CreatedAt: now, Database: db, Dump: c.Dump, RunnerVersion: version.Version}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	rd, wr := io.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); wr.CloseWithError(c.Backup(ctx, wr)) }()
	e, err := s.Publish(ctx, m, rd)
	rd.Close()
	cancel()
	<-done
	if err != nil {
		return err
	}
	return o.printEntries(s, []s3.Entry{e})
}

func (o options) download(ctx context.Context, s *s3.Store, e s3.Entry) (err error) {
	target := os.Getenv(o.targetEnv)
	if o.command == "restore" && !o.yes {
		u, err := url.Parse(target)
		if err != nil || u.Hostname() == "" {
			return errArgs
		}
		fmt.Fprintf(os.Stderr, "Restore %s (version %q, SHA-256 %q) to %q? Type yes to continue: ", s.URI(e.Object.Key), e.Object.VersionID, e.Object.SHA256, u.Host+u.Path)
		var answer string
		if _, err := fmt.Fscanln(os.Stdin, &answer); err != nil || answer != "yes" {
			return errDeclined
		}
	}
	// Keep the manifest identity intact for a failure receipt, including
	// when downloading fails before a digest can be computed.
	pending := o.command == "verify" && e.Key != ""
	defer func() {
		if pending && err != nil {
			recordInterrupted(ctx, s, e, "Downloading", err)
		}
	}()
	dir, err := os.MkdirTemp("", "restora-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	f, err := os.CreateTemp(dir, "archive-")
	if err != nil {
		return err
	}
	defer f.Close()
	sum, err := s.DownloadExternal(ctx, e.Object, o.format, f)
	if err != nil {
		return err
	}
	if o.command == "verify" {
		pending = false
		if e.Key == "" {
			e.Object.SHA256 = sum
		}
		return o.verify(ctx, s, e, f)
	}
	if _, err = f.Seek(0, 0); err != nil {
		return err
	}
	c := postgres.Config{URL: target, Major: o.major, Scratch: dir, OperationUID: rand.Text()}
	if err := c.Restore(ctx, f, engine.PostgresCustom); err != nil {
		return err
	}
	if o.output == "json" {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"success": true, "key": e.Object.Key, "scope": e.Manifest.Dump.Scope})
	}
	fmt.Fprintln(os.Stdout, "Restore succeeded")
	return nil
}
