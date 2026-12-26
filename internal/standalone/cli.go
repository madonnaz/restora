// Package standalone provides the Kubernetes-independent CLI commands.
package standalone

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/madonnaz/restora/internal/htmlreport"
	"github.com/madonnaz/restora/internal/version"
	"io"
	"net/url"
	"os"
	"path"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/aws/smithy-go"
	"github.com/madonnaz/restora/pkg/checks"
	"github.com/madonnaz/restora/pkg/engine"
	"github.com/madonnaz/restora/pkg/engine/postgres"
	"github.com/madonnaz/restora/pkg/manifest"
	"github.com/madonnaz/restora/pkg/storage/s3"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/yaml"
	goyaml "sigs.k8s.io/yaml/goyaml.v2"
)

var (
	errArgs     = errors.New("InvalidConfiguration")
	errChecks   = errors.New("CheckFailed")
	errDeclined = errors.New("RestoreCancelled")
	errDocker   = errors.New("SandboxFailed")
)

type options struct {
	plan, deep, progress                    bool
	selector                                s3.Selector
	stats                                   s3.SelectionStats
	html                                    *htmlreport.Receipt
	command, uri, key, sourceEnv, targetEnv string
	policyUID, major, checksum, version     string
	format, compression, output, image, ca  string
	latest, yes                             bool
	timeout                                 time.Duration
	verificationStarted                     time.Time
	downloadDuration                        time.Duration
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
	case "inspect", "verify", "doctor":
	default:
		return o, errArgs
	}
	if o.command == "verify" || o.command == "restore" || o.command == "doctor" {
		f.StringVar(&o.major, "postgres-version", "", "external PostgreSQL major version")
		f.StringVar(&o.checksum, "sha256", "", "external SHA-256")
		f.StringVar(&o.version, "version-id", "", "S3 version ID")
	}
	if o.command == "restore" || o.command == "verify" {
		f.BoolVar(&o.progress, "progress", false, "write transfer progress to stderr")
	}
	if o.command == "restore" {
		f.StringVar(&checkFile, "checks", "", "require matching checks for latest verified selection")
		f.BoolVar(&o.plan, "plan", false, "preview only")
		f.BoolVar(&o.latest, "latest-verified", false, "select latest verified backup")
		f.BoolVar(&o.yes, "yes", false, "confirm restore")
		f.StringVar(&o.targetEnv, "target-url-env", "", "target URL environment variable")
	}
	if o.command == "doctor" {
		f.BoolVar(&o.deep, "deep", false, "stream archive and verify expected checksum")
		f.StringVar(&o.selector.Match, "match", "", "match a key relative to the prefix")
		f.DurationVar(&o.selector.MinAge, "min-age", 0, "minimum age")
		f.DurationVar(&o.selector.MaxAge, "max-age", 0, "freshness limit")
		f.StringVar(&o.selector.ChecksumSuffix, "checksum-suffix", "", "optional SHA-256 sidecar")
		f.BoolVar(&o.selector.ChecksumRequired, "require-checksum", false, "require SHA-256 sidecar")
	}
	if o.command == "verify" || o.command == "doctor" {
		f.StringVar(&checkFile, "checks", "", "YAML list of verification checks")
		f.StringVar(&o.image, "runner-image", "", "sandbox image")
		f.StringVar(&o.format, "format", "", "pg_dump_custom, pg_dump_plain, mysqldump, xbstream or xbcloud")
		f.StringVar(&o.compression, "compression", "", "gzip for external plain SQL")
	}
	if f.Parse(args[1:]) != nil || f.NArg() != 0 || o.timeout <= 0 || (o.output != "json" && o.output != "table" && !(o.command == "verify" && o.output == "html")) {
		return o, errArgs
	}
	// Explicitly empty flags often come from an unset CI variable.
	// Never silently downgrade a constrained verification or selection.
	f.Visit(func(v *flag.Flag) {
		switch v.Name {
		case "checks", "policy-uid", "version-id", "sha256", "match", "runner-image":
			if strings.TrimSpace(v.Value.String()) == "" {
				err = errArgs
			}
		}
	})
	if err != nil {
		return o, err
	}
	o.cfg.Bucket, o.key, err = s3.ParseURI(o.uri)
	if err != nil {
		return o, errArgs
	}
	q := o.selector
	if o.plan && o.yes || strings.HasPrefix(o.image, "-") {
		return o, errArgs
	}
	if q.MinAge < 0 || q.MaxAge < 0 || q.MaxAge > 0 && q.MinAge > q.MaxAge || strings.Contains(q.ChecksumSuffix, "/") {
		return o, errArgs
	}
	if q.Match == "" {
		if q.MinAge != 0 || q.MaxAge != 0 || q.ChecksumRequired || q.ChecksumSuffix != "" {
			return o, errArgs
		}
	} else if o.version != "" || o.checksum != "" || o.key != "" && !strings.HasSuffix(o.key, "/") {
		return o, errArgs
	}
	if o.command == "backup" || o.command == "list" || o.latest || q.Match != "" {
		o.cfg.Prefix = o.key
		o.key = ""
	} else if o.key == "" || strings.HasSuffix(o.key, "/") {
		return o, errArgs
	}
	if o.command == "backup" && os.Getenv(o.sourceEnv) == "" || o.command == "restore" && !o.plan && os.Getenv(o.targetEnv) == "" {
		return o, errArgs
	}
	isManifest := path.Base(o.key) == "manifest.json"
	if o.command == "inspect" && !isManifest {
		return o, errArgs
	}
	if o.policyUID != "" && o.command == "restore" && !o.latest && !isManifest {
		return o, errArgs
	}
	if o.command == "verify" || o.command == "restore" || o.command == "doctor" {
		if o.version == "null" {
			return o, errArgs
		}
		if o.latest || isManifest {
			if o.major != "" || o.checksum != "" || o.version != "" || o.format != "" || o.compression != "" {
				return o, errArgs
			}
		} else {
			if o.percona() {
				if o.major != "" || o.image == "" || (o.format == "xbcloud" && !strings.HasSuffix(o.key+q.Match, ".md5")) {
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
			if !o.percona() && o.format != "pg_dump_custom" && o.format != "pg_dump_plain" || o.compression != "" && ((o.format != "pg_dump_plain" && o.format != "mysqldump") || o.compression != "gzip") {
				return o, errArgs
			}
		}
	}
	if checkFile != "" && o.command == "restore" && !o.latest {
		return o, errArgs
	}
	if checkFile != "" {
		b, err := os.ReadFile(checkFile)
		// UnmarshalStrict only reads the first document. Reject trailing rules.
		dec := goyaml.NewDecoder(bytes.NewReader(b))
		var document any
		if err != nil || dec.Decode(&document) != nil || dec.Decode(&document) != io.EOF || yaml.UnmarshalStrict(b, &o.checks) != nil || len(o.checks) == 0 || len(o.checks) > 1024 {
			return o, errArgs
		}
		names := map[string]bool{}
		for _, c := range o.checks {
			if names[c.Name] || c.Name == "" || c.Severity != "" && c.Severity != "Error" && c.Severity != "Warning" {
				return o, errArgs
			}
			names[c.Name] = true
			// The runner decodes the wire fields as resource.Quantity before
			// calculating its digest. Compare the same canonical representation.
			if size := c.DatabaseSize; size != nil {
				for _, bound := range []*string{&size.Min, &size.Max} {
					if *bound == "" {
						continue
					}
					n, e := resource.ParseQuantity(*bound)
					if e != nil || n.Sign() < 0 {
						return o, errArgs
					}
					*bound = n.String()
				}
			}
			count := 0
			for _, set := range []bool{c.TableExists != nil, c.ColumnExists != nil, c.SchemaExists != nil, c.DatabaseSize != nil, c.RowCount != nil, c.SQL != nil, c.DataFreshness != nil} {
				if set {
					count++
				}
			}
			if o.percona() && c.SQL == nil || count != 1 || c.DataFreshness != nil && !isManifest && !o.latest && c.DataFreshness.RelativeTo != "VerificationTime" {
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
		if o.output == "html" {
			o.html = &htmlreport.Receipt{}
		}
		err = o.run(ctx)
		if o.html != nil {
			if o.html.Operation == "" {
				if err == nil {
					return 1
				}
				_, reason := failure(ctx, err)
				if htmlreport.Failure(os.Stdout, reason) != nil {
					return 1
				}
			} else if o.html.Render(os.Stdout) != nil {
				fmt.Fprintln(os.Stderr, "cannot render verification report")
				return 1
			}
		}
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
	case err == errRunner || err == errSpace || err == errFormat || err == errStale:
		return 1, err.Error()
	case errors.Is(err, s3.ErrChecksumNotFound):
		return 1, "ChecksumNotFound"
	case errors.Is(err, s3.ErrInvalidKey):
		return 2, "InvalidObjectKey"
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
	var remote smithy.APIError
	if errors.As(err, &remote) {
		switch remote.ErrorCode() {
		case "Forbidden", "AccessDenied", "InvalidAccessKeyId", "SignatureDoesNotMatch", "ExpiredToken":
			return 1, "StorageAccessDenied"
		}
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
	case o.selector.Match != "":
		e.Object, err = store.SelectWithStats(ctx, o.selector, &o.stats)
		if err != nil {
			_, reason := failure(ctx, err)
			if writeErr := json.NewEncoder(os.Stdout).Encode(map[string]any{"readOnly": true, "selection": o.stats, "reason": reason}); writeErr != nil {
				return writeErr
			}
			return err
		}
	case o.latest:
		expected := ""
		if len(o.checks) > 0 {
			expected = checks.Digest(o.checks)
		}
		e, err = store.LatestMatching(ctx, o.policyUID, expected)
	case path.Base(o.key) == "manifest.json":
		if o.plan || o.command == "doctor" {
			e, err = store.Inspect(ctx, o.key)
		} else {
			e, err = store.Resolve(ctx, o.key)
		}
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
	if o.plan || o.command == "doctor" {
		return o.preview(ctx, store, e)
	}
	return o.download(ctx, store, e)
}

func (o options) printEntries(store *s3.Store, entries []s3.Entry) error {
	if o.output == "json" {
		return json.NewEncoder(os.Stdout).Encode(entries)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tPOLICY UID\tCREATED\tSCOPE\tBYTES\tVERIFIED\tMANIFEST\tDATA CHECKS")
	for _, e := range entries {
		state, dataChecks := "unknown", "unknown"
		if e.Latest != nil {
			state = fmt.Sprint(e.Latest.Result.Success)
			dataChecks = e.Latest.Result.Summary.Description()
		}
		m := e.Manifest
		fmt.Fprintf(w, "%q\t%q\t%s\t%s\t%d\t%s\t%s\t%s\n", m.ID, m.PolicyUID, m.CreatedAt.Format(time.RFC3339), m.Dump.Scope, e.Object.Size, state, store.URI(e.Key), dataChecks)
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
	downloadStarted := time.Now()
	var dst io.Writer = f
	if o.progress {
		dst = io.MultiWriter(f, o.meter("Downloading", e.Object.Size))
	}
	sum, err := s.DownloadExternal(ctx, e.Object, o.format, dst)
	o.downloadDuration = time.Since(downloadStarted)
	if err != nil {
		return err
	}
	if o.command == "verify" {
		pending = false
		if e.Key == "" {
			e.Object.SHA256 = sum
		}
		if o.progress {
			fmt.Fprintln(os.Stderr, "Restoring and checking in isolated runner")
		}
		return o.verify(ctx, s, e, f)
	}
	if _, err = f.Seek(0, 0); err != nil {
		return err
	}
	c := postgres.Config{URL: target, Major: o.major, Scratch: dir, OperationUID: rand.Text()}
	if o.progress {
		c.RestoreProgress = o.meter("Sending to pg_restore", e.Object.Size)
	}
	if err := c.Restore(ctx, f, engine.PostgresCustom); err != nil {
		return err
	}
	if o.output == "json" {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"success": true, "key": e.Object.Key, "scope": e.Manifest.Dump.Scope})
	}
	fmt.Fprintln(os.Stdout, "Restore succeeded")
	return nil
}
