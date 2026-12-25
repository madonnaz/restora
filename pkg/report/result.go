// Package report defines the bounded runner to operator message.
package report

import (
	"encoding/json"
	"errors"
)

const MaxBytes = 3 * 1024

type Result struct {
	ChecksDigest    string   `json:"checksDigest,omitempty"`
	Version         int      `json:"version"`
	Operation       string   `json:"operation"`
	Success         bool     `json:"success"`
	Stage           string   `json:"stage"`
	Reason          string   `json:"reason,omitempty"`
	Summary         *Summary `json:"summary,omitempty"`
	DurationSeconds int64    `json:"durationSeconds"`
	ArtifactID      string   `json:"artifactId,omitempty"`
	ReportURI       string   `json:"reportURI,omitempty"`
	Truncated       bool     `json:"truncated,omitempty"`
}

type Summary struct {
	Total    int `json:"total"`
	Passed   int `json:"passed"`
	Failed   int `json:"failed"`
	Warnings int `json:"warnings"`
	Skipped  int `json:"skipped"`
}

func (r Result) Validate() error {
	if r.Version != 1 || r.Stage == "" || r.DurationSeconds < 0 || (!r.Success && r.Reason == "") {
		return errors.New("invalid runner result")
	}
	switch r.Operation {
	case "verify":
		if r.Success && r.Summary == nil {
			return errors.New("missing check summary")
		}
	case "discover", "inspect", "backup", "restore", "prune", "publish":
	default:
		return errors.New("unknown operation")
	}
	if s := r.Summary; s != nil {
		if min(s.Total, s.Passed, s.Failed, s.Warnings, s.Skipped) < 0 || s.Total > 1024 || max(s.Passed, s.Failed, s.Warnings, s.Skipped) > s.Total || s.Passed+s.Failed+s.Warnings+s.Skipped != s.Total || (r.Success && (s.Failed > 0 || s.Skipped > 0)) {
			return errors.New("inconsistent check summary")
		}
	}
	return nil
}

func (r Result) Encode() ([]byte, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(r)
	if len(data) > MaxBytes {
		return nil, errors.New("runner summary exceeds termination log budget")
	}
	return data, err
}

func Parse(data []byte) (*Result, error) {
	if len(data) > MaxBytes {
		return nil, errors.New("oversized runner result")
	}
	// A missing success flag must not be interpreted as a known restore failure.
	var envelope struct {
		Success *bool `json:"success"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil || envelope.Success == nil {
		return nil, errors.New("missing runner outcome")
	}
	var r Result
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	return &r, nil
}
