// The runner executes a single job. Only bounded, structured results leave it.
package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/madonnaz/restora/internal/version"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/aws/smithy-go"
	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/run"
	"github.com/madonnaz/restora/internal/scheduler"
	"github.com/madonnaz/restora/pkg/checks"
	"github.com/madonnaz/restora/pkg/engine"
	"github.com/madonnaz/restora/pkg/engine/percona"
	pg "github.com/madonnaz/restora/pkg/engine/postgres"
	"github.com/madonnaz/restora/pkg/manifest"
	"github.com/madonnaz/restora/pkg/report"
	"github.com/madonnaz/restora/pkg/storage/s3"
)

const scratch = "/work"

func convert(from, to any) error {
	b, e := json.Marshal(from)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, to)
}
func main() {
	var t run.Task
	if len(os.Args) != 2 || json.Unmarshal([]byte(os.Getenv("RESTORA_TASK")), &t) != nil {
		os.Exit(2)
	}
	op := os.Args[1]
	start := time.Now()
	out := run.Outcome{Result: report.Result{Version: 1, Operation: t.Operation, Stage: "Preparing"}}
	if op == "sandbox" {
		out.Operation = "verify"
	}
	ctx := context.Background()
	if (op == "fetch" || op == "sandbox") && (t.Format == "xbstream" || t.Format == "xbcloud" || t.Format == "mysqldump") {
		var cancel context.CancelFunc
		ctx, cancel = percona.Guard(ctx)
		defer cancel()
	}
	err := execute(ctx, op, t, &out)
	if errors.Is(context.Cause(ctx), percona.ErrSpace) {
		err = percona.ErrSpace
		out.Reason = "InsufficientScratchSpace"
	}
	out.DurationSeconds = int64(time.Since(start).Seconds())
	out.Success = err == nil
	if err != nil && out.Reason == "" {
		out.Reason = pg.Reason(err)
		var remote smithy.APIError
		var network net.Error
		switch {
		case errors.As(err, &remote):
			switch remote.ErrorCode() {
			case "AccessDenied", "InvalidAccessKeyId", "SignatureDoesNotMatch":
				out.Reason = "AccessDenied"
			case "SlowDown", "ServiceUnavailable", "RequestTimeout", "InternalError":
				out.Reason = "StorageUnavailable"
			default:
				out.Reason = "StorageError"
			}
		case errors.As(err, &network) && network.Timeout():
			out.Reason = "NetworkTimeout"
		}
		for _, x := range []error{manifest.ErrUnsupportedVersion, s3.ErrChecksumNotFound, s3.ErrVersionRequired, s3.ErrChecksum, s3.ErrNotFound, s3.ErrChanged, s3.ErrReadOnly, s3.ErrInvalidKey} {
			if errors.Is(err, x) {
				out.Reason = x.Error()
			}
		}
	}
	b, _ := json.Marshal(out)
	if len(b) > report.MaxBytes {
		out.Results = nil
		out.Truncated = true
		b, _ = json.Marshal(out)
	}
	if len(b) > report.MaxBytes {
		os.Exit(2)
	}
	if os.Getenv("RESTORA_TERMINATION") == "1" {
		if os.WriteFile("/dev/termination-log", b, 0600) != nil {
			os.Exit(2)
		}
	} else {
		fmt.Println(string(b))
	}
	if err != nil {
		os.Exit(1)
	}
}
func database(t run.Task) pg.Config {
	c := pg.Config{URL: os.Getenv("DATABASE_URL"), Major: t.Major, Scratch: scratch, OperationUID: t.UID}
	p := t.Postgres
	if p == nil {
		return c
	}
	if p.Auth.URLSecretRef == nil {
		host := string(p.Host)
		port := int32(5432)
		if p.Port != nil {
			port = *p.Port
		}
		user := url.User(string(p.Auth.Username))
		if p.Auth.SecretRef != nil {
			user = url.UserPassword(os.Getenv("DB_USER"), os.Getenv("DB_PASSWORD"))
		}
		u := url.URL{Scheme: "postgresql", Host: net.JoinHostPort(host, fmt.Sprint(port)), User: user, Path: "/" + string(p.Database)}
		c.URL = u.String()
	}
	if ssl := p.Auth.SSL; ssl != nil {
		c.SSLMode = ssl.Mode
		if ssl.CASecretRef != nil {
			c.CACert = "/tls/ca.crt"
		}
		if ssl.ClientCertSecretRef != nil {
			c.ClientCert = "/tls/tls.crt"
			c.ClientKey = "/work/tls.key"
			key, e := os.ReadFile("/tls/tls.key")
			if e != nil || os.WriteFile(c.ClientKey, key, 0600) != nil {
				c.URL = ""
			}
		}
	}
	c.ConnectTimeout = scheduler.Duration(p.ConnectTimeout, 10*time.Second)
	if p.Options != nil {
		_ = convert(p.Options, &c.Dump)
	}
	return c
}

func store(ctx context.Context, t run.Task) (*s3.Store, error) {
	v := t.S3
	c := s3.Config{Bucket: string(v.Bucket), Region: string(v.Region), Prefix: t.Prefix, Endpoint: v.Endpoint, ReadOnly: t.ReadOnly, ForcePathStyle: v.ForcePathStyle, WorkloadIdentity: v.Auth == nil || v.Auth.SecretRef == nil}
	if a := v.Auth; a != nil {
		if role := a.AssumeRole; role != nil {
			c.RoleARN = string(role.RoleARN)
			c.ExternalID = role.ExternalID
			c.SessionName = role.SessionName
			if c.SessionName == "" {
				c.SessionName = "restora-" + t.UID
			}
		}
		if a.SSL != nil && a.SSL.CASecretRef != nil {
			var err error
			c.CA, err = os.ReadFile("/s3/ca.crt")
			if err != nil {
				return nil, err
			}
		}
	}
	return s3.New(ctx, c)
}
func execute(ctx context.Context, op string, t run.Task, out *run.Outcome) error {
	if op == "sandbox" {
		return sandbox(ctx, t, out)
	}
	c := database(t)
	var db manifest.Database
	if op == "discover" || op == "backup" {
		out.Stage = "Discovering"
		var err error
		db, err = c.Discover(ctx)
		if err != nil {
			return err
		}
		out.Database = &api.SourceInfo{Engine: "postgres", Version: db.Version, MajorVersion: strings.Split(db.Version, ".")[0]}
		if op == "discover" {
			return nil
		}
	}
	out.Stage = "Connecting"
	st, err := store(ctx, t)
	if err != nil {
		out.Reason = "StorageUnavailable"
		return err
	}
	switch op {
	case "prune":
		out.Stage = "Pruning"
		return prune(ctx, st, t)
	case "inspect":
		err = st.Probe(ctx)
		if err != nil {
			out.Reason = "AccessUnconfirmed"
		}
		return err
	case "backup":
		out.Stage = "Dumping"
		d, err := c.ResolveDump(ctx)
		if err != nil {
			return err
		}
		defer c.CloseSnapshot()
		m := manifest.Manifest{ID: t.UID, BackupUID: t.UID, PolicyUID: t.PolicyUID, Policy: t.Policy, Database: db, CreatedAt: t.Started, RunnerVersion: version.Version, Dump: d}
		r, w := io.Pipe()
		dumpCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); w.CloseWithError(c.Backup(dumpCtx, w)) }()
		defer func() { cancel(); r.Close(); <-done }()
		entry, err := st.Publish(ctx, m, r)
		if err != nil {
			return err
		}
		out.Stage = "Publishing"
		out.Artifact = artifact(st, entry.Object, entry.Manifest.Dump.Scope, entry.Manifest.Artifact.Format)
		out.Artifact.ManifestURI = st.URI(entry.Key)
		return nil
	case "publish":
		out.Stage = "Publishing"
		e, err := st.Resolve(ctx, t.ManifestKey)
		if err != nil {
			return err
		}
		if !matchesPlan(t, e) || t.Publish == nil {
			return s3.ErrChanged
		}
		a := t.Publish.Artifact
		if a == nil || a.URI != st.URI(e.Object.Key) || a.VersionID != e.Object.VersionID || a.Checksum == nil || a.Checksum.Value != t.SHA256 {
			return s3.ErrChanged
		}
		details := struct {
			*run.Outcome
			Dump manifest.Dump `json:"dump"`
		}{t.Publish, e.Manifest.Dump}
		return st.WriteReport(ctx, e, t.UID, t.Publish.Result, details)
	case "fetch", "restore":
		out.Stage = "Downloading"
		var o s3.Object
		scope := "unknown"
		if t.ManifestKey != "" {
			entry, e := st.Resolve(ctx, t.ManifestKey)
			if e != nil {
				return e
			}
			if !matchesPlan(t, entry) {
				return s3.ErrChanged
			}
			o = entry.Object
			scope = entry.Manifest.Dump.Scope
		} else if x := t.Existing; x != nil {
			sel := s3.Selector{Match: string(x.Match), MinAge: scheduler.Duration(x.MinAge, 0), MaxAge: scheduler.Duration(x.MaxAge, 0)}
			if x.Checksum != nil {
				sel.ChecksumSuffix = x.Checksum.Suffix
				if sel.ChecksumSuffix == "" {
					sel.ChecksumSuffix = ".sha256"
				}
				sel.ChecksumRequired = x.Checksum.Required
			}
			o, err = st.Select(ctx, sel)
		} else {
			o, err = st.External(ctx, t.Key, t.VersionID)
			o.SHA256 = t.SHA256
		}
		if err != nil {
			return err
		}
		if op == "restore" && (o.SHA256 == "" || t.Format != "pg_dump_custom") {
			return s3.ErrChecksum
		}
		// Preserve the exact identity even if download or integrity checks fail.
		out.Artifact = artifact(st, o, scope, t.Format)
		if t.ManifestKey != "" {
			out.Artifact.ManifestURI = st.URI(t.ManifestKey)
		}
		out.LastModified = &o.LastModified
		f, err := os.OpenFile("/work/backup", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		defer f.Close()
		keep := false
		defer func() {
			if !keep {
				_ = os.Remove(f.Name())
			}
		}()
		downloadStart := time.Now()
		sum, err := st.DownloadExternal(ctx, o, t.Format, f)
		if err == nil && o.SHA256 == "" {
			out.ComputedOnly = true
			out.Artifact.Checksum = &api.Hash{Algorithm: "sha256", Value: sum}
		}
		out.DownloadDuration = time.Since(downloadStart).Round(time.Millisecond).String()
		if err != nil {
			return err
		}
		if op == "fetch" {
			if err := f.Close(); err != nil {
				return err
			}
			keep = true
			return nil
		}
		if _, err = f.Seek(0, 0); err != nil {
			return err
		}
		out.Stage = "Restoring"
		restoreStart := time.Now()
		err = c.Restore(ctx, f, engine.PostgresCustom)
		out.RestoreDuration = time.Since(restoreStart).Round(time.Millisecond).String()
		return err
	}
	return errors.New("invalid operation")
}

func artifact(st *s3.Store, o s3.Object, scope, format string) *api.Artifact {
	a := &api.Artifact{URI: st.URI(o.Key), VersionID: o.VersionID, SizeBytes: o.Size, Scope: scope, Format: format}
	if o.SHA256 != "" {
		a.Checksum = &api.Hash{Algorithm: "sha256", Value: o.SHA256}
	}
	return a
}
func sandbox(ctx context.Context, t run.Task, out *run.Outcome) (failure error) {
	for _, key := range []string{"AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_CONTAINER_CREDENTIALS_FULL_URI", "AZURE_FEDERATED_TOKEN_FILE", "GOOGLE_APPLICATION_CREDENTIALS", "AWS_SECRET_ACCESS_KEY", "DATABASE_URL"} {
		if os.Getenv(key) != "" {
			return pg.ErrIsolationRequired
		}
	}
	out.Stage = "StartingSandbox"
	verificationTime := t.VerificationStarted
	if verificationTime.IsZero() {
		verificationTime = time.Now().UTC()
	}
	if t.Existing != nil || t.Key != "" {
		t.Started = time.Time{}
	}
	if err := offline(); err != nil {
		return pg.ErrIsolationRequired
	}
	if t.Format == "xbstream" || t.Format == "xbcloud" || t.Format == "mysqldump" {
		if t.Input == "" {
			t.Input = "/work/backup"
			defer os.Remove(t.Input)
		}
		for _, rule := range t.Checks {
			if rule.SQL == nil {
				out.Reason = "UnsupportedCheck"
				return errors.New("only SQL checks supported")
			}
		}
		f, err := os.Open(t.Input)
		if err != nil {
			return err
		}
		defer f.Close()
		start := time.Now()
		var box *percona.Sandbox
		if t.Format == "mysqldump" {
			box, err = percona.StartLogical(ctx, f, t.Compression, &out.Stage)
		} else {
			box, err = percona.Start(ctx, f, &out.Stage)
		}
		out.RestoreDuration = time.Since(start).Round(time.Millisecond).String()
		if err != nil {
			out.Reason = "PerconaRestoreFailed"
			var code percona.ServerError
			if errors.As(err, &code) {
				out.Reason = "PerconaServerErrorMY" + string(code)
			}
			return err
		}
		defer box.Close()
		out.Stage = "Checking"
		return runChecks(ctx, t, out, box, verificationTime)
	}
	c := pg.Config{Isolated: true, Scratch: scratch, Major: t.Major}
	box, err := c.StartSandbox(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if err := box.Close(context.Background()); err != nil && failure == nil {
			out.Reason = "SandboxCleanupFailed"
			failure = err
		}
	}()
	if t.Input == "" {
		t.Input = "/work/backup"
		defer os.Remove(t.Input)
	}
	f, err := os.Open(t.Input)
	if err != nil {
		return err
	}
	defer f.Close()
	var r io.Reader = f
	if t.Compression == "gzip" {
		z, e := gzip.NewReader(f)
		if e != nil {
			return e
		}
		defer z.Close()
		r = z
	}
	out.Stage = "Restoring"
	start := time.Now()
	err = box.Restore(ctx, r, engine.Format(t.Format))
	out.RestoreDuration = time.Since(start).Round(time.Millisecond).String()
	if err != nil {
		return err
	}
	out.Stage = "Checking"
	stats, e := checks.Statistics(ctx, box)
	if e != nil {
		return e
	}
	out.Statistics = &api.Statistics{}
	if e = convert(stats, out.Statistics); e != nil {
		return e
	}
	return runChecks(ctx, t, out, box, verificationTime)
}
func runChecks(ctx context.Context, t run.Task, out *run.Outcome, box checks.Queryer, verificationTime time.Time) error {
	var err error
	var rules []checks.Check
	if err = convert(t.Checks, &rules); err != nil {
		return err
	}
	out.ChecksDigest = checks.Digest(rules)
	checksStart := time.Now()
	result := checks.Run(ctx, box, rules, checks.Options{Timeout: scheduler.Duration(t.CheckTimeout, 30*time.Second), BackupTime: t.Started, VerificationTime: verificationTime})
	out.ChecksDuration = time.Since(checksStart).Round(time.Millisecond).String()
	out.Summary = &result.Summary
	if err = convert(result.Results, &out.Results); err != nil {
		return err
	}
	if result.Summary.Failed != 0 || result.Summary.Skipped != 0 {
		out.Reason = "ChecksFailed"
		return errors.New("checks failed")
	}
	return nil
}

// A changed manifest must never transfer a verification or restore to another copy.
func matchesPlan(t run.Task, e s3.Entry) bool {
	return t.BackupUID != "" && t.BackupUID == e.Manifest.BackupUID && t.PolicyUID != "" && t.PolicyUID == e.Manifest.PolicyUID &&
		t.SHA256 != "" && t.SHA256 == e.Object.SHA256 && t.VersionID == e.Object.VersionID &&
		t.Format == e.Manifest.Artifact.Format && t.Major == strings.Split(e.Manifest.Database.Version, ".")[0]
}
