package report

import (
	"os"
	"strings"
	"testing"
)

func TestResult(t *testing.T) {
	data, err := os.ReadFile("../../examples/result.json")
	if err != nil {
		t.Fatal(err)
	}
	r, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Encode(); err != nil {
		t.Fatal(err)
	}
	r.Success = true
	if _, err := r.Encode(); err == nil {
		t.Fatal("failed checks marked successful")
	}
	r.Summary.Failed = 0
	r.Summary.Warnings = 1
	if _, err := r.Encode(); err != nil {
		t.Fatal(err)
	}
	r.ReportURI = strings.Repeat("x", MaxBytes)
	if _, err := r.Encode(); err == nil {
		t.Fatal("oversized result")
	}
	if _, err := Parse([]byte(`{"version":1,"operation":"restore","stage":"Restoring","reason":"Interrupted"}`)); err == nil {
		t.Fatal("accepted missing outcome")
	}
}
