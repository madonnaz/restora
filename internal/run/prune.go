package run

// Prune pins the exact immutable artifacts approved for a single cleanup run.
type Prune struct {
	Limit  int32
	Copies []PruneCopy
	Keep   []PruneCopy
}
type PruneCopy struct {
	UID, ManifestKey, SHA256, VersionID string
	Size                                int64
	Verified                            bool
}
