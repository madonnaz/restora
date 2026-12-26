// Package htmlreport renders a single verification without scripts or network access.
package htmlreport

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/pkg/report"
)

//go:embed report.html
var page string
var layout = template.Must(template.New("report").Parse(page))

type Receipt struct {
	Modified string `json:"lastModified,omitempty"`
	report.Result
	Scope     string          `json:"scope"`
	Key       string          `json:"key"`
	Details   json.RawMessage `json:"details"`
	URI       string          `json:"uri,omitempty"`
	VersionID string          `json:"versionId,omitempty"`
	Format    string          `json:"format,omitempty"`
	Checksum  string          `json:"checksum,omitempty"`
	SHA256    string          `json:"sha256,omitempty"`
	Started   string          `json:"startedAt,omitempty"`
	Finished  string          `json:"completedAt,omitempty"`
	Download  string          `json:"downloadDuration,omitempty"`
}

type view struct {
	Advice        string          `json:"advice,omitempty"`
	ChecksDigest  string          `json:"checksDigest,omitempty"`
	RulesDigest   string          `json:"rulesDigest,omitempty"`
	RunnerProfile string          `json:"runnerProfile,omitempty"`
	Kind          string          `json:"kind"`
	SchemaVersion int             `json:"schemaVersion"`
	UID           string          `json:"uid,omitempty"`
	PolicyUID     string          `json:"policyUID,omitempty"`
	Age           string          `json:"age,omitempty"`
	Sandbox       string          `json:"sandbox,omitempty"`
	Name          string          `json:"name,omitempty"`
	Phase         string          `json:"phase,omitempty"`
	Reason        string          `json:"reason,omitempty"`
	Stage         string          `json:"stage,omitempty"`
	Scope         string          `json:"scope,omitempty"`
	Location      string          `json:"location,omitempty"`
	VersionID     string          `json:"versionID,omitempty"`
	Format        string          `json:"format,omitempty"`
	Checksum      string          `json:"checksum,omitempty"`
	Digest        string          `json:"digest,omitempty"`
	Started       string          `json:"started,omitempty"`
	Finished      string          `json:"finished,omitempty"`
	Duration      string          `json:"duration,omitempty"`
	Download      string          `json:"download,omitempty"`
	Restore       string          `json:"restore,omitempty"`
	Checks        string          `json:"checks,omitempty"`
	Previous      string          `json:"previous,omitempty"`
	Modified      string          `json:"modified,omitempty"`
	Summary       *report.Summary `json:"summary,omitempty"`
	Results       []api.Result    `json:"results,omitempty"`
	Truncated     bool            `json:"truncated"`
}

func (v view) render(w io.Writer, format string) error {
	v.Kind = "RestoraVerificationReport"
	v.SchemaVersion = 1
	if v.Phase == "" {
		v.Phase = "Pending"
	}
	if v.Phase == "Succeeded" && v.Checksum == "Failed" {
		return errors.New("inconsistent verification status")
	}
	// An old export may record a successful operation without its check
	// summary. Preserve it for inspection without asserting a verified pass.
	if v.Phase == "Succeeded" && v.Summary == nil {
		v.Phase = "Unknown"
		v.Reason = "MissingCheckSummary"
	}
	v.Advice = report.Advice(v.Reason)
	if v.Summary != nil {
		result := report.Result{Version: 1, Operation: "verify", Stage: "Report", Success: v.Phase == "Succeeded", Summary: v.Summary, Reason: "Report"}
		if err := result.Validate(); err != nil {
			return err
		}
		if len(v.Results) < v.Summary.Total {
			v.Truncated = true
		}
		if len(v.Results) > v.Summary.Total {
			return errors.New("inconsistent check count")
		}
	}
	if v.Summary != nil {
		remaining := map[string]int{"Passed": v.Summary.Passed, "Failed": v.Summary.Failed, "Warning": v.Summary.Warnings, "Skipped": v.Summary.Skipped}
		for _, r := range v.Results {
			if remaining[r.Status] <= 0 {
				return errors.New("inconsistent check result")
			}
			remaining[r.Status]--
		}
	}
	start, e1 := time.Parse(time.RFC3339, v.Started)
	end, e2 := time.Parse(time.RFC3339, v.Finished)
	if e1 == nil && e2 == nil && !end.Before(start) {
		v.Duration = end.Sub(start).Round(time.Millisecond).String()
	}
	if modified, err := time.Parse(time.RFC3339, v.Modified); err == nil && e1 == nil && !modified.After(start) {
		v.Age = start.Sub(modified).Truncate(time.Second).String()
	}
	if format == "json" {
		return json.NewEncoder(w).Encode(v)
	}
	if format != "html" {
		return errors.New("invalid report format")
	}
	return layout.Execute(w, v)
}

func Verification(w io.Writer, obj *api.Verification, previous *api.Snapshot) error {
	return ExportVerification(w, obj, previous, "html")
}

func ExportVerification(w io.Writer, obj *api.Verification, previous *api.Snapshot, format string) error {
	s := obj.Status
	v := view{RulesDigest: s.RulesDigest, RunnerProfile: s.RunnerProfile, UID: string(obj.UID), PolicyUID: s.PolicyUID, Name: obj.Namespace + "/" + obj.Name, Phase: s.Phase, Stage: s.Stage, Scope: s.Scope, Checksum: s.Checksum, Download: s.DownloadDuration, Restore: s.RestoreDuration, Checks: s.ChecksDuration, Results: s.Results, Truncated: s.Truncated}
	if s.StartedAt != nil {
		v.Started = s.StartedAt.UTC().Format(time.RFC3339)
	}
	if s.CompletedAt != nil {
		v.Finished = s.CompletedAt.UTC().Format(time.RFC3339)
	}
	if s.LastModified != nil {
		v.Modified = s.LastModified.UTC().Format(time.RFC3339)
	}
	if a := s.Artifact; a != nil {
		v.Location = a.URI
		v.VersionID = a.VersionID
		v.Format = a.Format
		if a.Checksum != nil {
			v.Digest = a.Checksum.Algorithm + " " + a.Checksum.Value
		}
	}
	if previous != nil && previous.Artifact != nil {
		v.Previous = previous.Artifact.URI
	}
	for _, c := range s.Conditions {
		if c.Type == "Succeeded" && c.Status == "False" {
			v.Reason = c.Reason
		}
	}
	if t := s.Summary; t != nil {
		v.Summary = &report.Summary{Total: int(t.Total), Passed: int(t.Passed), Failed: int(t.Failed), Skipped: int(t.Skipped), Warnings: int(t.Warnings)}
	}
	return v.render(w, format)
}

func (r Receipt) Render(w io.Writer) error { return r.export(w, "html") }
func (r Receipt) export(w io.Writer, format string) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if r.Operation != "verify" || r.Key == "" {
		return errors.New("expected verification receipt")
	}
	var details struct {
		Success *bool        `json:"success"`
		Restore string       `json:"restoreDuration"`
		Checks  string       `json:"checksDuration"`
		Results []api.Result `json:"results"`
	}
	if err := json.Unmarshal(r.Details, &details); err != nil || (details.Success != nil && *details.Success != r.Success) {
		return errors.New("invalid verification details")
	}
	v := view{ChecksDigest: r.ChecksDigest, Modified: r.Modified, Name: "Standalone", Phase: "Failed", Reason: r.Reason, Stage: r.Stage, Scope: r.Scope, Location: r.URI, VersionID: r.VersionID, Format: r.Format, Checksum: r.Checksum, Digest: r.SHA256, Started: r.Started, Finished: r.Finished, Download: r.Download, Restore: details.Restore, Checks: details.Checks, Summary: r.Summary, Results: details.Results, Truncated: r.Truncated}
	if r.Started == "" && r.DurationSeconds > 0 {
		v.Sandbox = fmt.Sprintf("%d s", r.DurationSeconds)
	}
	if v.Digest != "" {
		v.Digest = "sha256 " + v.Digest
	}
	if v.Location == "" {
		v.Location = r.Key
	}
	if r.Success {
		v.Phase = "Succeeded"
	}
	return v.render(w, format)
}

// FromJSON reads data only. It never uses kubeconfig or contacts storage.
func FromJSON(w io.Writer, in io.Reader) error { return ExportFromJSON(w, in, "html") }

func ExportFromJSON(w io.Writer, in io.Reader, format string) error {
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || len(data) > limit {
		return errors.New("cannot read report input (8 MiB limit)")
	}
	var kind struct {
		Kind    string
		Success *bool
	}
	if json.Unmarshal(data, &kind) != nil {
		return errors.New("invalid JSON")
	}
	if kind.Kind == "RestoraVerificationReport" {
		var v view
		if json.Unmarshal(data, &v) != nil || v.SchemaVersion != 1 || v.Name == "" {
			return errors.New("invalid report document")
		}
		return v.render(w, format)
	}
	if kind.Kind == "Verification" {
		var obj api.Verification
		if json.Unmarshal(data, &obj) != nil || obj.Name == "" || obj.APIVersion != "restora.sh/v1alpha1" {
			return errors.New("invalid Verification")
		}
		return ExportVerification(w, &obj, nil, format)
	}
	var r Receipt
	if kind.Success == nil || json.Unmarshal(data, &r) != nil {
		return errors.New("expected standalone verify JSON or Kubernetes Verification")
	}
	return r.export(w, format)
}

// Failure only receives a sanitized reason, never an SDK or subprocess error.
func Failure(w io.Writer, reason string) error {
	v := view{Name: "Standalone", Phase: "Failed", Reason: reason}
	if reason == "ChecksumMismatch" {
		v.Checksum = "Failed"
	}
	return v.render(w, "html")
}
