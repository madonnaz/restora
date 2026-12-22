package v1alpha1

import "encoding/hex"

// MatchesManagedCopy requires the same evidence in the CLI and the controller.
// An external object with no trusted digest cannot authorize managed recovery.
func (a *Artifact) MatchesManagedCopy(b *Artifact) bool {
	if a == nil || b == nil || a.URI == "" || a.URI != b.URI || a.VersionID != b.VersionID ||
		a.SizeBytes <= 0 || a.SizeBytes != b.SizeBytes || a.Format != "pg_dump_custom" || a.Format != b.Format ||
		a.Checksum == nil || b.Checksum == nil || a.Checksum.Algorithm != "sha256" ||
		len(a.Checksum.Value) != 64 || *a.Checksum != *b.Checksum {
		return false
	}
	_, err := hex.DecodeString(a.Checksum.Value)
	return err == nil
}
