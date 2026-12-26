package s3

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/madonnaz/restora/pkg/manifest"
	"github.com/madonnaz/restora/pkg/report"
)

const maxMetadata = 8 << 20

type Entry struct {
	Key      string            `json:"key"`
	Manifest manifest.Manifest `json:"manifest"`
	Object   Object            `json:"object"`
	Latest   *Verification     `json:"latest,omitempty"`
}

type Verification struct {
	PolicyUID   string          `json:"policyUID,omitempty"`
	UID         string          `json:"uid"`
	BackupUID   string          `json:"backupUID"`
	SHA256      string          `json:"sha256"`
	CompletedAt time.Time       `json:"completedAt"`
	Result      report.Result   `json:"result"`
	Details     json.RawMessage `json:"details,omitempty"`
}

func segment(id string) bool { return validKey(id) && !strings.Contains(id, "/") }

func (s *Store) Publish(ctx context.Context, m manifest.Manifest, r io.Reader) (Entry, error) {
	if s.readOnly {
		return Entry{}, ErrReadOnly
	}
	if !segment(m.ID) {
		return Entry{}, ErrInvalidKey
	}
	m.CreatedAt = m.CreatedAt.UTC()
	dir := m.CreatedAt.Format("2006/01/02/") + m.ID + "/"
	key := dir + "manifest.json"
	m.SchemaVersion = manifest.Version
	// Reject invalid metadata before opening a multipart upload.
	m.Artifact = manifest.Artifact{File: "backup.dump", Format: "pg_dump_custom", SizeBytes: 1, SHA256: strings.Repeat("0", 64)}
	if err := m.Validate(); err != nil {
		return Entry{}, err
	}
	obj, err := s.Upload(ctx, dir+m.Artifact.File, r)
	if err != nil {
		return Entry{}, err
	}
	m.Artifact.SizeBytes = obj.Size
	m.Artifact.SHA256 = obj.SHA256
	m.Artifact.VersionID = obj.VersionID
	if err := s.putJSON(ctx, key, m); err != nil {
		return Entry{}, err
	}
	return Entry{Key: key, Manifest: m, Object: obj}, nil
}

func (s *Store) putJSON(ctx context.Context, key string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) > maxMetadata {
		return errors.New("S3 metadata too large")
	}
	return s.put(ctx, key, data)
}

func (s *Store) readManifest(ctx context.Context, meta Object) (manifest.Manifest, error) {
	if path.Base(meta.Key) != "manifest.json" {
		return manifest.Manifest{}, ErrInvalidKey
	}
	data, err := s.read(ctx, meta, maxMetadata)
	if err != nil {
		return manifest.Manifest{}, err
	}
	m, err := manifest.Parse(data)
	if err != nil {
		return manifest.Manifest{}, err
	}
	return *m, nil
}

func (s *Store) ReadManifest(ctx context.Context, key string) (manifest.Manifest, error) {
	meta, err := s.Stat(ctx, key, "")
	if err != nil {
		return manifest.Manifest{}, err
	}
	return s.readManifest(ctx, meta)
}

func (s *Store) WriteReport(ctx context.Context, e Entry, uid string, result report.Result, details any) error {
	if s.readOnly {
		return ErrReadOnly
	}
	if !segment(uid) || !validKey(e.Key) || path.Base(e.Key) != "manifest.json" {
		return ErrInvalidKey
	}
	if err := e.Manifest.Validate(); err != nil {
		return err
	}
	if err := result.Validate(); err != nil {
		return err
	}
	if result.Operation != "verify" || result.ArtifactID != "" && result.ArtifactID != e.Manifest.ID || e.Object.SHA256 != e.Manifest.Artifact.SHA256 {
		return ErrChanged
	}
	// A caller may have held this entry for the entire duration of a restore.
	// Do not attach its result to a replacement manifest or changed object.
	current, err := s.Resolve(ctx, e.Key)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current.Manifest, e.Manifest) || current.Object.Key != e.Object.Key || current.Object.ETag != e.Object.ETag || current.Object.VersionID != e.Object.VersionID || current.Object.Size != e.Object.Size || !current.Object.LastModified.Equal(e.Object.LastModified) {
		return ErrChanged
	}
	data, err := json.Marshal(details)
	if err != nil {
		return err
	}
	v := Verification{UID: uid, PolicyUID: e.Manifest.PolicyUID, BackupUID: e.Manifest.BackupUID, SHA256: e.Manifest.Artifact.SHA256, CompletedAt: time.Now().UTC(), Result: result, Details: data}
	return s.putJSON(ctx, path.Join(path.Dir(e.Key), "verifications", uid+".json"), v)
}

// reports only accepts receipts bound to this manifest. Malformed receipts
// fail selection rather than silently promoting a superseded successful check.
func (s *Store) reports(ctx context.Context, e Entry, visit func(Object, *Verification)) error {
	prefix := path.Join(path.Dir(e.Key), "verifications") + "/"
	err := s.walk(ctx, prefix, func(obj Object) error {
		file := strings.TrimPrefix(obj.Key, prefix)
		if !segment(file) || !strings.HasSuffix(file, ".json") {
			return nil
		}
		ref, err := s.Stat(ctx, obj.Key, "")
		if err != nil {
			return err
		}
		if ref.ETag != obj.ETag {
			return ErrChanged
		}
		data, err := s.read(ctx, ref, maxMetadata)
		if err != nil {
			return err
		}
		var v Verification
		if err := json.Unmarshal(data, &v); err != nil {
			return err
		}
		if !segment(v.UID) || v.PolicyUID != "" && v.PolicyUID != e.Manifest.PolicyUID || v.Result.ArtifactID != "" && v.Result.ArtifactID != e.Manifest.ID || v.UID+".json" != file || v.BackupUID != e.Manifest.BackupUID || v.SHA256 != e.Manifest.Artifact.SHA256 || v.CompletedAt.IsZero() || v.Result.Operation != "verify" || v.Result.Validate() != nil {
			return ErrChanged
		}
		visit(ref, &v)
		return nil
	})
	// List may skip an orphaned manifest when the dump is gone. A disappearing
	// receipt is different: we cannot safely determine the last attempt.
	if errors.Is(err, ErrNotFound) {
		return ErrChanged
	}
	return err
}

func (s *Store) entry(ctx context.Context, key string, m manifest.Manifest, receipts bool) (Entry, error) {
	o, err := s.Stat(ctx, path.Join(path.Dir(key), m.Artifact.File), m.Artifact.VersionID)
	if err != nil {
		return Entry{}, err
	}
	if o.Size != m.Artifact.SizeBytes || version(o.VersionID) != nil && o.VersionID != m.Artifact.VersionID {
		return Entry{}, ErrChanged
	}
	o.SHA256 = m.Artifact.SHA256
	e := Entry{Key: key, Manifest: m, Object: o}
	if !receipts {
		return e, nil
	}
	err = s.reports(ctx, e, func(_ Object, v *Verification) {
		if e.Latest == nil || v.CompletedAt.After(e.Latest.CompletedAt) || v.CompletedAt.Equal(e.Latest.CompletedAt) && !v.Result.Success {
			e.Latest = v
		}
	})
	return e, err
}

func (s *Store) Inspect(ctx context.Context, key string) (Entry, error) {
	m, err := s.ReadManifest(ctx, key)
	if err != nil {
		return Entry{}, err
	}
	return s.entry(ctx, key, m, true)
}

func (s *Store) List(ctx context.Context, policyUID string) ([]Entry, error) {
	entries := []Entry{}
	err := s.walk(ctx, "", func(o Object) error {
		if path.Base(o.Key) != "manifest.json" {
			return nil
		}
		m, err := s.readManifest(ctx, o)
		if err != nil {
			return err
		}
		if policyUID != "" && m.PolicyUID != policyUID {
			return nil
		}
		e, err := s.entry(ctx, o.Key, m, true)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		entries = append(entries, e)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i].Manifest, entries[j].Manifest
		if a.CreatedAt.Equal(b.CreatedAt) {
			return a.BackupUID > b.BackupUID
		}
		return a.CreatedAt.After(b.CreatedAt)
	})
	return entries, nil
}

func (s *Store) LatestVerified(ctx context.Context, policyUID string) (Entry, error) {
	return s.LatestMatching(ctx, policyUID, "")
}

// LatestMatching only considers the most recent result for each artifact.
func (s *Store) LatestMatching(ctx context.Context, policyUID, digest string) (Entry, error) {
	entries, err := s.List(ctx, policyUID)
	if err != nil {
		return Entry{}, err
	}
	for _, e := range entries {
		if policyUID == "" {
			policyUID = e.Manifest.PolicyUID
		}
		if e.Manifest.PolicyUID != policyUID {
			return Entry{}, ErrAmbiguousPolicy
		}
	}
	for _, e := range entries {
		if e.Latest != nil && e.Latest.Result.Success && (digest == "" || e.Latest.Result.ChecksDigest == digest) {
			return e, nil
		}
	}
	return Entry{}, ErrNoVerifiedBackup
}

// DeleteEntry requires the caller's policy ownership and protection lock.
// The manifest is retained until all identified objects have been removed.
func (s *Store) DeleteEntry(ctx context.Context, e Entry) error {
	if s.readOnly {
		return ErrReadOnly
	}
	meta, err := s.Stat(ctx, e.Key, "")
	if err != nil {
		return err
	}
	m, err := s.readManifest(ctx, meta)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(m, e.Manifest) || path.Base(path.Dir(e.Key)) != m.ID || e.Object.Key != path.Join(path.Dir(e.Key), m.Artifact.File) || e.Object.VersionID != m.Artifact.VersionID || e.Object.SHA256 != m.Artifact.SHA256 || e.Object.ETag == "" {
		return ErrChanged
	}
	// Without versioning, a same-size overwrite cannot be distinguished by
	// HeadObject alone. Recheck the digest and bind DELETE to that ETag.
	if e.Object.VersionID == "" {
		if _, err := s.Download(ctx, e.Object, io.Discard); err != nil {
			return err
		}
	}
	objects := []Object{e.Object}
	var latest *Verification
	if err := s.reports(ctx, e, func(o Object, v *Verification) {
		objects = append(objects, o)
		if latest == nil || v.CompletedAt.After(latest.CompletedAt) || v.CompletedAt.Equal(latest.CompletedAt) && !v.Result.Success {
			latest = v
		}
	}); err != nil {
		return err
	}
	if !reflect.DeepEqual(latest, e.Latest) {
		return ErrChanged
	}
	objects = append(objects, meta)
	for _, o := range objects {
		if o.VersionID == "null" || o.ETag == "" {
			return ErrVersionRequired
		}
	}
	for _, o := range objects {
		_, err = s.client.DeleteObject(ctx, &sdk.DeleteObjectInput{Bucket: &s.bucket, Key: aws.String(s.prefix + o.Key), VersionId: version(o.VersionID), IfMatch: &o.ETag})
		if err != nil {
			return normalize(err)
		}
	}
	return nil
}

// Resolve pins the archive beside a known manifest without ListBucket access.
func (s *Store) Resolve(ctx context.Context, key string) (Entry, error) {
	m, err := s.ReadManifest(ctx, key)
	if err != nil {
		return Entry{}, err
	}
	return s.entry(ctx, key, m, false)
}
