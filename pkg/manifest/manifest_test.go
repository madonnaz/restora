package manifest

import (
	"errors"
	"os"
	"testing"
)

func TestManifest(t *testing.T) {
	data, err := os.ReadFile("../../examples/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	for label, mutate := range map[string]func(*Manifest){
		"traversal":              func(m *Manifest) { m.Artifact.File = "../backup.dump" },
		"checksum":               func(m *Manifest) { m.Artifact.SHA256 = "invalid" },
		"partial":                func(m *Manifest) { m.Dump.Scope = "full" },
		"owner":                  func(m *Manifest) { m.PolicyUID = "" },
		"unexplained exclusions": func(m *Manifest) { m.Dump.ExcludeTables = nil },
		"invalid compression":    func(m *Manifest) { n := 23; m.Dump.Compression.Level = &n },
		"submillisecond timeout": func(m *Manifest) { m.Dump.LockWaitTimeout = "1us" },
		"wrong engine":           func(m *Manifest) { m.Database.Engine = "mysql" },
	} {
		t.Run(label, func(t *testing.T) {
			bad := *m
			mutate(&bad)
			if bad.Validate() == nil {
				t.Fatal("accepted invalid manifest")
			}
		})
	}
	m.SchemaVersion++
	if !errors.Is(m.Validate(), ErrUnsupportedVersion) {
		t.Fatal("expected unsupported version")
	}
}
