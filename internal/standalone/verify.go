package standalone

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"github.com/madonnaz/restora/internal/version"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/madonnaz/restora/internal/htmlreport"
	"github.com/madonnaz/restora/pkg/checks"
	"github.com/madonnaz/restora/pkg/report"
	"github.com/madonnaz/restora/pkg/storage/s3"
)

type limitedOutput struct{ buf bytes.Buffer }

func (w *limitedOutput) Write(b []byte) (int, error) {
	if w.buf.Len()+len(b) > report.MaxBytes+1 {
		return 0, errDocker
	}
	return w.buf.Write(b)
}

func (o options) percona() bool {
	return o.format == "xbstream" || o.format == "xbcloud" || o.format == "mysqldump"
}
func (o options) dockerArgs(name, archive string) []string {
	image := o.image
	if image == "" {
		image = version.Runner(o.major)
	}

	user, mount, work := "999:999", "--tmpfs", "/work:uid=999,gid=999,mode=0700"
	if o.percona() {
		user, mount, work = "1001:1001", "--mount", "type=volume,dst=/var/lib/mysql"
	}
	args := []string{"run", "--rm", "--name", name, "--network", "none", "--user", user, "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--pids-limit", "256", "--memory", "2g", "--cpus", "2", mount, work, "--mount", "type=bind,src=" + archive + ",dst=/input/backup,readonly", "-e", "RESTORA_TASK", image, "sandbox"}
	return args
}

func (o options) verify(ctx context.Context, s *s3.Store, e s3.Entry, f *os.File) (err error) {
	pending := e.Key != ""
	defer func() {
		if pending && err != nil {
			recordInterrupted(ctx, s, e, "StartingSandbox", err)
		}
	}()
	archive, err := filepath.Abs(f.Name())
	if err != nil || strings.ContainsAny(archive, ",\"\r\n") || strings.HasPrefix(o.image, "-") {
		return errArgs
	}
	// The private parent directory remains mode 0700. Allow only the bound
	// file to be read by the container's unprivileged PostgreSQL user.
	if err = f.Chmod(0444); err != nil {
		return err
	}
	id := rand.Text()
	name := "restora-" + strings.ToLower(id)
	cmd := exec.CommandContext(ctx, "docker", o.dockerArgs(name, archive)...)
	task, err := json.Marshal(map[string]any{
		"Format": o.format, "Compression": o.compression, "Major": o.major, "Input": "/input/backup", "Started": e.Manifest.CreatedAt, "VerificationStarted": o.verificationStarted, "Checks": o.checks,
	})
	if err != nil || len(task) > 120<<10 {
		return errArgs
	}
	// Forward the task by environment name to avoid placing SQL in process arguments.
	cmd.Env = append(os.Environ(), "RESTORA_TASK="+string(task))
	var output limitedOutput
	cmd.Stdout = &output
	runErr := cmd.Run()
	if ctx.Err() != nil {
		clean, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = exec.CommandContext(clean, "docker", "rm", "-f", name).Run()
		return ctx.Err()
	}
	data := bytes.TrimSpace(output.buf.Bytes())
	r, data := sandboxResult(data, runErr, o.checks)
	if e.Key != "" {
		r.ArtifactID = e.Manifest.ID
		if err = s.WriteReport(ctx, e, id, *r, json.RawMessage(data)); err != nil {
			return err
		}
		pending = false
	} else {
		r.ArtifactID = e.Object.SHA256
	}
	scope := e.Manifest.Dump.Scope
	if scope == "" {
		scope = "unknown"
	}
	if o.percona() && o.format != "mysqldump" && r.Success {
		scope = "full"
	}
	receipt := htmlreport.Receipt{
		Result: *r, Scope: scope, Key: e.Object.Key, Details: data,
		URI: s.URI(e.Object.Key), VersionID: e.Object.VersionID, Format: o.format, SHA256: e.Object.SHA256,
		Checksum: "Computed only", Started: o.verificationStarted.Format(time.RFC3339Nano), Finished: time.Now().UTC().Format(time.RFC3339Nano),
		Download: o.downloadDuration.Round(time.Millisecond).String()}
	if !e.Object.LastModified.IsZero() {
		receipt.Modified = e.Object.LastModified.UTC().Format(time.RFC3339)
	}
	if e.Key != "" || o.checksum != "" {
		receipt.Checksum = "Passed"
	}
	if o.output == "html" {
		*o.html = receipt
	} else if o.output == "json" {
		if err := json.NewEncoder(os.Stdout).Encode(receipt); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(os.Stdout, "VERIFIED\tSCOPE\tSECONDS\tARTIFACT\tDATA CHECKS\n%t\t%s\t%d\t%s\t%s\n", r.Success, scope, r.DurationSeconds, s.URI(e.Object.Key), r.Summary.Description()); err != nil {
			return err
		}
	}
	if !r.Success {
		if advice := report.Advice(r.Reason); advice != "" {
			fmt.Fprintln(os.Stderr, advice)
		}
		if r.Summary != nil && r.Summary.Failed > 0 {
			return errChecks
		}
		return errDocker
	}
	return nil
}

// Never promote missing, contradictory or incomplete sandbox results. Emit a
// safe failed receipt so an older success cannot remain the latest result.
func sandboxResult(data []byte, runErr error, rules []checks.Check) (*report.Result, []byte) {
	r, err := report.Parse(data)
	if err == nil && r.Operation == "verify" && r.Success == (runErr == nil) && (!r.Success || r.Summary.Total == len(rules) && (len(rules) == 0 && r.ChecksDigest == "" || r.ChecksDigest == checks.Digest(rules))) {
		return r, data
	}
	r = &report.Result{Version: 1, Operation: "verify", Stage: "StartingSandbox", Reason: "SandboxFailed"}
	data, _ = json.Marshal(r)
	return r, data
}

// A managed verification that stops before the sandbox produces its result
// must invalidate an earlier success when storage is still reachable.
func recordInterrupted(ctx context.Context, s *s3.Store, e s3.Entry, stage string, cause error) {
	if e.Key == "" {
		return
	}
	_, reason := failure(ctx, cause)
	r := report.Result{Version: 1, Operation: "verify", ArtifactID: e.Manifest.ID, Stage: stage, Reason: reason}
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.WriteReport(write, e, rand.Text(), r, nil); err != nil {
		fmt.Fprintln(os.Stderr, "Warning: failed to record verification failure, the catalog may be stale")
	}
}
