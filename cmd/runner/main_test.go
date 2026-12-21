package main

import (
	"github.com/madonnaz/restora/internal/run"
	"github.com/madonnaz/restora/pkg/manifest"
	"github.com/madonnaz/restora/pkg/storage/s3"
	"testing"
)

func TestManagedIdentity(t *testing.T) {
	task := run.Task{BackupUID: "copy", PolicyUID: "policy", SHA256: "expected", VersionID: "v1", Format: "pg_dump_custom", Major: "17"}
	entry := s3.Entry{Manifest: manifest.Manifest{BackupUID: "copy", PolicyUID: "policy", Artifact: manifest.Artifact{Format: "pg_dump_custom"}, Database: manifest.Database{Version: "17.3"}}, Object: s3.Object{SHA256: "expected", VersionID: "v1"}}
	if !matchesPlan(task, entry) {
		t.Fatal("matching artifact rejected")
	}
	for field, mutate := range map[string]func(*s3.Entry){
		"backup":   func(e *s3.Entry) { e.Manifest.BackupUID = "other" },
		"policy":   func(e *s3.Entry) { e.Manifest.PolicyUID = "other" },
		"checksum": func(e *s3.Entry) { e.Object.SHA256 = "other" },
		"version":  func(e *s3.Entry) { e.Object.VersionID = "v2" },
		"format":   func(e *s3.Entry) { e.Manifest.Artifact.Format = "pg_dump_plain" },
		"database": func(e *s3.Entry) { e.Manifest.Database.Version = "16.5" },
	} {
		e := entry
		mutate(&e)
		if matchesPlan(task, e) {
			t.Errorf("changed %s accepted", field)
		}
	}
}
