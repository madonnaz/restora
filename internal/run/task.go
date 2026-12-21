// Package run contains the non-secret job contract. Database and S3
// credentials are delivered separately to only the container using them.
package run

import (
	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/pkg/report"
	"time"
)

type Task struct {
	Prune                                                                      *Prune
	Operation, UID, PolicyUID, Policy, Major, Prefix                           string
	Format, Compression, Input, Key, VersionID, SHA256, ManifestKey, BackupUID string
	S3                                                                         api.S3
	ReadOnly                                                                   bool
	Postgres                                                                   *api.Postgres
	Existing                                                                   *api.ExistingBackups
	Checks                                                                     []api.Check
	CheckTimeout                                                               api.Duration
	Started, VerificationStarted                                               time.Time
	Publish                                                                    *Outcome
}
type Outcome struct {
	report.Result
	ComputedOnly     bool            `json:"computedOnly,omitempty"`
	Artifact         *api.Artifact   `json:"artifact,omitempty"`
	Database         *api.SourceInfo `json:"database,omitempty"`
	LastModified     *time.Time      `json:"lastModified,omitempty"`
	DownloadDuration string          `json:"downloadDuration,omitempty"`
	ChecksDuration   string          `json:"checksDuration,omitempty"`
	RestoreDuration  string          `json:"restoreDuration,omitempty"`
	Statistics       *api.Statistics `json:"statistics,omitempty"`
	Results          []api.Result    `json:"results,omitempty"`
}
