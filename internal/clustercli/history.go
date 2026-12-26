package clustercli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/controller"
	"github.com/madonnaz/restora/internal/htmlreport"
	"github.com/madonnaz/restora/internal/readiness"
	"k8s.io/apimachinery/pkg/api/meta"
)

type historyRow struct {
	Name     string       `json:"name"`
	Time     string       `json:"time"`
	Phase    string       `json:"phase"`
	Reason   string       `json:"reason,omitempty"`
	Restore  string       `json:"restoreDuration,omitempty"`
	URI      string       `json:"uri,omitempty"`
	Version  string       `json:"versionId,omitempty"`
	Bytes    int64        `json:"sizeBytes,omitempty"`
	Rules    string       `json:"rules"`
	Summary  *api.Summary `json:"summary,omitempty"`
	Warnings []string     `json:"warnings,omitempty"`
}

func (r historyRow) DataChecks() string { return checkDescription(r.Summary) }

type historyReport struct {
	Policy     string       `json:"policy"`
	Successful int          `json:"successful"`
	Limited    bool         `json:"limited"`
	Runs       []historyRow `json:"runs"`
}

var historyPage = template.Must(template.New("history").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none';style-src 'unsafe-inline'">
<title>Restora · {{.Policy}}</title>
<style>body{background:#101820;color:#eef3f8;font:16px/1.5 system-ui;margin:5% auto;padding:0 5%;max-width:980px}header{color:#ff945d;letter-spacing:.15em;font-weight:700}h1,code{overflow-wrap:anywhere}article{border-top:1px solid #66727d;padding:18px 0}strong{color:#ffbf91}strong.Succeeded{color:#5ce6b8}small,code{color:#b4c6d3}span{display:inline-block;margin-right:2em} @media print{body,strong,code,small,strong.Succeeded,header{background:white;color:black}article{break-inside:avoid}}</style>
<header>RESTORA / VERIFICATION HISTORY</header><h1>{{.Policy}}</h1>
<p>{{.Successful}} succeeded · {{len .Runs}} attempts shown</p>
<small>Retained records only. {{if .Limited}}Result limit reached. {{end}}Historical successes may use older rules. Object paths may be sensitive.</small>
{{range .Runs}}<article><span>{{.Time}}</span><strong class="{{.Phase}}">{{.Phase}}</strong> {{.Reason}}
<div><code>{{.Name}} · {{.URI}} {{.Version}}</code></div>
<span>Rules · {{.Rules}}</span>{{if .Restore}}<span>Restore · {{.Restore}}</span>{{end}}{{if .Bytes}}<span>{{.Bytes}} bytes</span>{{end}}
<span>Data checks · {{.DataChecks}}</span>
{{range .Warnings}}<strong>{{.}}</strong> {{end}}</article>{{end}}</html>`))

func (o options) history(out io.Writer, p *api.BackupPolicy, vs []api.Verification, storage *api.BackupStorage) int {
	h := historyReport{Policy: p.Namespace + "/" + p.Name, Runs: []historyRow{}}
	cutoff := time.Now().Add(-o.since)
	digest := controller.RulesDigest(p, storage)
	for i := range vs {
		v := &vs[i]
		s := v.Status
		stamp := v.CreationTimestamp.Time
		if s.CompletedAt != nil {
			stamp = s.CompletedAt.Time
		}
		if o.since != 0 && stamp.Before(cutoff) {
			continue
		}
		if len(h.Runs) >= o.limit {
			h.Limited = true
			break
		}
		row := historyRow{Name: v.Name, Time: stamp.UTC().Format(time.RFC3339), Phase: s.Phase, Restore: s.RestoreDuration, Summary: s.Summary, Rules: "changed"}
		if s.Phase == "" {
			row.Phase = "Pending"
		}
		if s.RulesDigest == "" || digest == "" {
			row.Rules = "unknown"
		} else if s.RulesDigest == digest {
			row.Rules = "current"
		}
		if a := s.Artifact; a != nil {
			row.URI = a.URI
			row.Version = a.VersionID
			row.Bytes = a.SizeBytes
		}
		if s.Phase == "Succeeded" {
			h.Successful++
		} else if cond := meta.FindStatusCondition(s.Conditions, "Succeeded"); cond != nil {
			row.Reason = cond.Reason
		}
		if cfg := p.Spec.Verification; cfg != nil && cfg.Anomalies != nil && cfg.Anomalies.Enabled {
			row.Warnings = readiness.Anomalies(vs[i:])
		}
		h.Runs = append(h.Runs, row)
	}
	return o.writeHistory(out, h)
}
func (o options) writeHistory(out io.Writer, h historyReport) int {
	var err error
	switch o.output {
	case "json":
		err = json.NewEncoder(out).Encode(h)
	case "html":
		err = historyPage.Execute(out, h)
	default:
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "TIME (UTC)\tRESULT\tRULES\tRESTORE\tBYTES\tARTIFACT\tREASON\tWARNINGS\tDATA CHECKS")
		for _, r := range h.Runs {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%q\t%s\t%s\t%s\n", r.Time, safeCell(r.Phase), r.Rules, safeCell(r.Restore), r.Bytes, r.URI, safeCell(r.Reason), strings.Join(r.Warnings, ","), r.DataChecks())
		}
		err = w.Flush()
	}
	if err != nil {
		return fail(1, "cannot write history")
	}
	return 0
}

func safeCell(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return '?'
		}
		return r
	}, s)
}

// Local receipts are historical observations only. They never authorize recovery.
func (o options) localHistory(out io.Writer) int {
	files, err := os.ReadDir(o.input)
	if err != nil {
		return fail(1, "cannot read history directory")
	}
	h := historyReport{Policy: "Local reports", Runs: []historyRow{}}
	cutoff := time.Now().Add(-o.since)
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		info, err := file.Info()
		if err != nil || !info.Mode().IsRegular() {
			return fail(1, "expected regular JSON files")
		}
		f, err := os.Open(filepath.Join(o.input, file.Name()))
		if err != nil {
			return fail(1, "cannot open local report")
		}
		var buf bytes.Buffer
		err = htmlreport.ExportFromJSON(&buf, f, "json")
		f.Close()
		var doc struct {
			Name, Phase, Reason, Restore, Location, VersionID, Finished string
			Summary                                                     *api.Summary
		}
		if err != nil || json.Unmarshal(buf.Bytes(), &doc) != nil {
			return fail(1, "invalid verification report in directory")
		}
		stamp, err := time.Parse(time.RFC3339, doc.Finished)
		if err != nil || (doc.Phase != "Succeeded" && doc.Phase != "Failed") {
			return fail(1, "local history requires completed reports with timestamps")
		}
		if o.since != 0 && stamp.Before(cutoff) {
			continue
		}
		h.Runs = append(h.Runs, historyRow{Name: doc.Name, Time: stamp.UTC().Format(time.RFC3339Nano), Phase: doc.Phase, Reason: doc.Reason, Restore: doc.Restore, URI: doc.Location, Version: doc.VersionID, Summary: doc.Summary, Rules: "unknown"})
	}
	sort.SliceStable(h.Runs, func(i, j int) bool {
		a, _ := time.Parse(time.RFC3339, h.Runs[i].Time)
		b, _ := time.Parse(time.RFC3339, h.Runs[j].Time)
		return a.After(b)
	})
	if len(h.Runs) > o.limit {
		h.Limited = true
		h.Runs = h.Runs[:o.limit]
	}
	for _, r := range h.Runs {
		if r.Phase == "Succeeded" {
			h.Successful++
		}
	}
	return o.writeHistory(out, h)
}
