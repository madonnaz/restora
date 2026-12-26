package standalone

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/madonnaz/restora/internal/version"
	"github.com/madonnaz/restora/pkg/storage/s3"
)

var errRunner = errors.New("RunnerUnavailable")
var errSpace = errors.New("InsufficientTemporarySpace")
var errFormat = errors.New("UnexpectedArchiveHeader")
var errStale = errors.New("StaleArtifact")

// Keep only enough bytes for archive magic, even for multi-GB objects.
type header []byte

func (h *header) Write(b []byte) (int, error) {
	*h = append(*h, b[:min(len(b), 8-len(*h))]...)
	return len(b), nil
}
func (o options) matches(h header) bool {
	b := string(h)
	switch {
	case o.compression == "gzip":
		return strings.HasPrefix(b, "\x1f\x8b\x08")
	case o.format == "pg_dump_custom":
		return strings.HasPrefix(b, "PGDMP")
	case o.format == "xbstream" || o.format == "xbcloud":
		return b == "XBSTCK01"
	default:
		return b != "XBSTCK01" && b != "" && !strings.HasPrefix(b, "\x1f\x8b") && !strings.HasPrefix(b, "PGDMP") && !strings.ContainsRune(b, 0)
	}
}

func (o options) preview(ctx context.Context, s *s3.Store, e s3.Entry) error {
	a := e.Object
	d := map[string]any{
		"readOnly": true, "uri": s.URI(a.Key), "format": o.format, "versionId": a.VersionID,
		"sizeBytes": a.Size, "expectedSHA256": a.SHA256, "scope": "unknown", "checksum": "NotChecked",
		"notice": "Metadata only. No target access or reservation. Restore reselects and validates the archive and empty target.",
	}
	stamp := a.LastModified
	if e.Key != "" {
		stamp = e.Manifest.CreatedAt
		d["manifest"] = s.URI(e.Key)
		d["scope"] = e.Manifest.Dump.Scope
		d["dump"] = e.Manifest.Dump
		d["policyUID"] = e.Manifest.PolicyUID
	}
	if e.Latest != nil {
		d["checksDigest"] = e.Latest.Result.ChecksDigest
		d["checksCompared"] = o.latest && len(o.checks) > 0
		d["verified"] = e.Latest.Result.Success
		d["checkedAt"] = e.Latest.CompletedAt
		d["checks"] = e.Latest.Result.Summary
	}
	d["age"] = time.Since(stamp).Truncate(time.Second).String()
	if o.percona() {
		d["perconaVersion"] = "8.0.36"
	} else {
		d["postgresVersion"] = o.major
	}
	var problem error
	if o.command == "doctor" {
		d["notice"] = "No restore or SQL executed. Runner presence does not establish compatibility. Allow extra space for unpacking and the database."
		if o.selector.Match != "" {
			d["selection"] = o.stats
			d["stale"] = a.Stale
			if a.Stale {
				problem = errStale
			}
		}
		if o.compression != "" {
			d["compression"] = o.compression
		}
		if o.image == "" {
			o.image = version.Runner(o.major)
		}
		d["checkCount"] = len(o.checks)
		d["runnerImage"] = o.image
		available := exec.CommandContext(ctx, "docker", "image", "inspect", "--", o.image).Run() == nil
		d["runnerAvailable"] = available
		if !available {
			problem = errRunner
		}
		if n, err := freeBytes(os.TempDir()); err == nil {
			d["temporaryFreeBytes"] = n
			if n < uint64(a.Size) {
				problem = errSpace
			}
		} else {
			d["temporarySpace"] = "Unknown"
		}
		if o.deep {
			var h header
			sum, err := s.DownloadExternal(ctx, a, o.format, &h)
			if err != nil {
				return err
			}
			if !o.matches(h) {
				return errFormat
			}
			d["computedSHA256"] = sum
			d["checksum"] = "ComputedOnly"
			if a.SHA256 != "" {
				d["checksum"] = "Passed"
			}
		}
	}
	enc := json.NewEncoder(os.Stdout)
	if o.output != "json" {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(d); err != nil {
		return err
	}
	return problem
}
