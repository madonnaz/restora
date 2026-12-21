// Package manifest defines the portable S3 backup catalog entry.
package manifest

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const Version = 1

var ErrUnsupportedVersion = errors.New("UnsupportedManifestVersion")
var pgVersion = regexp.MustCompile(`^(16|17|18)([.][0-9]+)?$`)

type Manifest struct {
	SchemaVersion int       `json:"schemaVersion"`
	ID            string    `json:"id"`
	BackupUID     string    `json:"backupUID"`
	PolicyUID     string    `json:"policyUID"`
	Policy        string    `json:"policy"`
	CreatedAt     time.Time `json:"createdAt"`
	Database      Database  `json:"database"`
	Artifact      Artifact  `json:"artifact"`
	Dump          Dump      `json:"dump"`
	RunnerVersion string    `json:"runnerVersion"`
}

type Database struct {
	Engine  string `json:"engine"`
	Version string `json:"version"`
	Name    string `json:"name"`
}

type Artifact struct {
	File      string `json:"file"`
	Format    string `json:"format"`
	SizeBytes int64  `json:"sizeBytes"`
	SHA256    string `json:"sha256"`
	VersionID string `json:"versionId,omitempty"`
}

type Dump struct {
	Scope            string      `json:"scope"`
	Compression      Compression `json:"compression"`
	LockWaitTimeout  string      `json:"lockWaitTimeout"`
	IncludeSchemas   []string    `json:"includeSchemas"`
	ExcludeSchemas   []string    `json:"excludeSchemas"`
	ExcludeTables    []string    `json:"excludeTables"`
	ExcludeTableData []string    `json:"excludeTableData"`
	Resolved         Resolved    `json:"resolved"`
}

type Compression struct {
	Algorithm string `json:"algorithm"`
	Level     *int   `json:"level,omitempty"`
}

type Resolved struct {
	ExcludedSchemas   []string `json:"excludedSchemas"`
	ExcludedTables    []string `json:"excludedTables"`
	TablesWithoutData []string `json:"tablesWithoutData"`
}

func Parse(data []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

func (m Manifest) Validate() error {
	if m.SchemaVersion != Version {
		return fmt.Errorf("%w: %d", ErrUnsupportedVersion, m.SchemaVersion)
	}
	if m.ID == "" || strings.ContainsAny(m.ID, "/\\") || m.ID == "." || m.ID == ".." || m.PolicyUID == "" || m.BackupUID == "" || m.Policy == "" || m.CreatedAt.IsZero() || m.RunnerVersion == "" {
		return errors.New("invalid backup identity")
	}
	if m.Database.Engine != "postgres" || !pgVersion.MatchString(m.Database.Version) || m.Database.Name == "" {
		return errors.New("unsupported database")
	}
	a := m.Artifact
	// v1 always stores one file beside manifest.json. Never resolve arbitrary paths.
	if a.File != "backup.dump" || a.Format != "pg_dump_custom" || a.SizeBytes <= 0 {
		return errors.New("invalid artifact")
	}
	if b, err := hex.DecodeString(a.SHA256); err != nil || len(b) != 32 {
		return errors.New("invalid SHA-256")
	}
	d := m.Dump
	if len(d.IncludeSchemas) > 0 && len(d.ExcludeSchemas) > 0 {
		return errors.New("conflicting schema filters")
	}
	scope := "full"
	if len(d.IncludeSchemas)+len(d.ExcludeSchemas)+len(d.ExcludeTables)+len(d.ExcludeTableData) > 0 {
		scope = "partial"
	}
	if d.Scope != scope {
		return errors.New("scope conflicts with filters")
	}
	switch d.Compression.Algorithm {
	case "zstd", "gzip", "lz4":
	case "none":
		if d.Compression.Level != nil {
			return errors.New("compression disabled with level")
		}
	default:
		return errors.New("unsupported compression")
	}
	if t, err := time.ParseDuration(d.LockWaitTimeout); err != nil || t <= 0 {
		return errors.New("invalid lock wait timeout")
	}
	return nil
}
