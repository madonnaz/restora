package htmlreport

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestOfflineReceipt(t *testing.T) {
	const input = `{"operation":"verify","version":1,"success":true,"key":"<script>alert(1)</script>","stage":"Checking","checksDigest":"v1:example","summary":{"total":1,"passed":1},"durationSeconds":7,"details":{"results":[{"name":"invoices","status":"Passed","actual":"<img src=x>"}],"secret":"never-print"}}`
	var buf bytes.Buffer
	if err := FromJSON(&buf, strings.NewReader(input)); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Succeeded", "invoices", "&lt;img", "&lt;script", "7 s", "Not reported", "v1:example"} {
		if !strings.Contains(buf.String(), s) {
			t.Errorf("missing %s", s)
		}
	}
	for _, s := range []string{"<script", "<img", "never-print"} {
		if strings.Contains(buf.String(), s) {
			t.Errorf("unsafe content %s", s)
		}
	}
	for _, bad := range []string{input + input, "{}", strings.Replace(input, "true", "false", 1), strings.Replace(input, "Passed", "Failed", 1), strings.Replace(input, "Passed", "Warning", 1), strings.Replace(input, "verify", "restore", 1)} {
		buf.Reset()
		if FromJSON(&buf, strings.NewReader(bad)) == nil || buf.Len() != 0 {
			t.Error("accepted invalid report")
		}
	}
}

func TestKubernetesJSON(t *testing.T) {
	const input = `{"apiVersion":"restora.sh/v1alpha1","kind":"Verification","metadata":{"name":"v","namespace":"test"},"spec":{"secret":"never-print"},"status":{"phase":"Failed","startedAt":"2026-12-01T04:00:00Z","completedAt":"2026-12-01T04:00:37Z","lastModified":"2026-12-01T02:00:00Z","conditions":[{"type":"Succeeded","status":"False","reason":"ChecksFailed"}],"summary":{"total":3,"passed":2,"failed":1},"truncated":true}}`
	var buf bytes.Buffer
	if err := FromJSON(&buf, strings.NewReader(input)); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"test/v", "ChecksFailed", "37s", "2h0m0s", "2 passed", "1 failed", "unavailable"} {
		if !strings.Contains(buf.String(), s) {
			t.Errorf("missing %s", s)
		}
	}
	if strings.Contains(buf.String(), "never-print") {
		t.Error("included spec")
	}
}

func TestPortableJSON(t *testing.T) {
	const input = `{"kind":"Verification","apiVersion":"restora.sh/v1alpha1","metadata":{"namespace":"ns","name":"v","uid":"id"},"spec":{"secret":"never-print"},"status":{"phase":"Failed","summary":{"total":1,"failed":1}}}`
	var buf bytes.Buffer
	if err := ExportFromJSON(&buf, strings.NewReader(input), "json"); err != nil {
		t.Fatal(err)
	}
	s := buf.String()
	if strings.Contains(s, "never-print") || !strings.Contains(s, `"truncated":true`) || !strings.Contains(s, `"uid":"id"`) {
		t.Fatal(s)
	}
	buf.Reset()
	if err := FromJSON(&buf, strings.NewReader(s)); err != nil || !strings.Contains(buf.String(), "ns/v") {
		t.Fatal(err)
	}
	if err := FromJSON(&buf, strings.NewReader(strings.Replace(s, `"schemaVersion":1`, `"schemaVersion":2`, 1))); err == nil {
		t.Fatal("accepted future schema")
	}
}

// The public JSON examples should reproduce the same evidence offline.
func TestPublicReports(t *testing.T) {
	for _, name := range []string{"recent", "stale", "future", "extension", "role"} {
		t.Run(name, func(t *testing.T) {
			base := "../../site/public/report-" + name
			data, err := os.ReadFile(base + ".json")
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(base + ".html")
			if err != nil {
				t.Fatal(err)
			}
			var got bytes.Buffer
			if err := FromJSON(&got, bytes.NewReader(data)); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got.Bytes(), want) {
				t.Fatal("published HTML differs from JSON replay")
			}
		})
	}
}

func TestCheckCoverage(t *testing.T) {
	const prefix = `{"kind":"RestoraVerificationReport","schemaVersion":1,"name":"old","phase":"Succeeded"`
	for _, tc := range []struct{ suffix, want, avoid string }{
		{`}`, "Data checks unknown", ">Succeeded<"},
		{`,"summary":{"total":0}}`, "Restore only.", "passed"},
		{`,"summary":{"total":1,"passed":1}}`, "1/1 passed", "Restore only."},
		{`,"summary":{"total":1,"warnings":1}}`, "1 with warnings", "1/1 passed"},
	} {
		var buf bytes.Buffer
		if err := FromJSON(&buf, strings.NewReader(prefix+tc.suffix)); err != nil || !strings.Contains(buf.String(), tc.want) || strings.Contains(buf.String(), tc.avoid) {
			t.Fatalf("want %q, avoid %q: %v %s", tc.want, tc.avoid, err, buf.String())
		}
	}
}
