package main

import (
	"context"
	"errors"
	"io"

	"github.com/madonnaz/restora/internal/run"
	"github.com/madonnaz/restora/pkg/storage/s3"
)

func prune(ctx context.Context, st *s3.Store, t run.Task) error {
	p := t.Prune
	if t.Operation != "prune" || t.ReadOnly || t.PolicyUID == "" || t.Policy == "" || p == nil || p.Limit < 1 || len(p.Keep) == 0 || len(p.Copies) == 0 || len(p.Copies) > int(p.Limit) {
		return errors.New("invalid prune plan")
	}
	// Reject an ambiguous batch before issuing the first deletion.
	entries := make([]s3.Entry, 0, len(p.Copies))
	seen := map[string]bool{}
	for i, x := range append(p.Copies, p.Keep...) {
		if x.UID == "" || seen[x.UID] {
			return s3.ErrChanged
		}
		seen[x.UID] = true
		e, err := st.Inspect(ctx, x.ManifestKey)
		if err != nil {
			return err
		}
		m := e.Manifest
		if m.PolicyUID != t.PolicyUID || m.Policy != t.Policy || m.ID != x.UID || m.BackupUID != x.UID || m.Artifact.SHA256 != x.SHA256 || m.Artifact.VersionID != x.VersionID || m.Artifact.SizeBytes != x.Size || x.ManifestKey != m.CreatedAt.UTC().Format("2006/01/02/")+x.UID+"/manifest.json" {
			return s3.ErrChanged
		}
		// A newer report from a standalone verification invalidates the plan.
		if (e.Latest != nil && e.Latest.Result.Success) != x.Verified {
			return s3.ErrChanged
		}
		if i < len(p.Copies) {
			entries = append(entries, e)
		} else if e.Object.VersionID == "" || e.Object.VersionID == "null" {
			// A same-size replacement of a protected object could otherwise leave
			// no recoverable backup after deleting the older one.
			if _, err := st.Download(ctx, e.Object, io.Discard); err != nil {
				return err
			}
		}
	}
	for _, e := range entries {
		if err := st.DeleteEntry(ctx, e); err != nil {
			return err
		}
	}
	return nil
}
