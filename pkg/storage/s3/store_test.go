package s3

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/madonnaz/restora/pkg/manifest"
	"github.com/madonnaz/restora/pkg/report"
)

func testStore(t *testing.T, h http.HandlerFunc) *Store {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	t.Setenv("AWS_ACCESS_KEY_ID", "testing")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "testing")
	t.Setenv("AWS_CONFIG_FILE", os.DevNull)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", os.DevNull)
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	s, err := New(t.Context(), Config{Endpoint: srv.URL, Bucket: "test-bucket", Prefix: "db", Region: "us-east-1", ForcePathStyle: true, CA: cert})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSelect(t *testing.T) {
	for _, tc := range []struct {
		pattern, key string
		match        bool
	}{
		{"**/*.dump", "a.dump", true}, {"**/*.dump", "x/y/a.dump", true}, {"*/?.dump", "x/a.dump", true}, {"*.dump", "x/a.dump", false}, {"x/[x].dump", "x/x.dump", false},
	} {
		re, err := glob(tc.pattern)
		if err != nil || re.MatchString(tc.key) != tc.match {
			t.Error(tc, err)
		}
	}
	s := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("list-type") == "2" {
			key := "a.dump"
			next := "<IsTruncated>true</IsTruncated><NextContinuationToken>more</NextContinuationToken>"
			if r.URL.Query().Get("continuation-token") == "more" {
				key = "b.dump"
				next = "<IsTruncated>false</IsTruncated>"
			}
			fmt.Fprintf(w, `<ListBucketResult>%s<Contents><Key>db/%s</Key><LastModified>2020-01-01T00:00:00.789Z</LastModified><ETag>"abc"</ETag><Size>3</Size></Contents></ListBucketResult>`, next, key)
			return
		}
		if r.URL.Path != "/test-bucket/db/b.dump" {
			t.Errorf("unexpected key %s", r.URL.Path)
		}
		w.Header().Set("Last-Modified", "Wed, 01 Jan 2020 00:00:00 GMT")
		w.Header().Set("ETag", `"abc"`)
		w.Header().Set("Content-Length", "3")
		w.Header().Set("x-amz-version-id", "v1")
		if r.Method == "GET" {
			if r.Header.Get("If-Match") != `"abc"` || r.URL.Query().Get("versionId") != "v1" {
				t.Error("identity not pinned")
			}
			fmt.Fprint(w, "abc")
		}
	})
	ctx := t.Context()
	o, err := s.Select(ctx, Selector{Match: "*.dump", MaxAge: time.Hour})
	if err != nil || o.Key != "b.dump" || !o.Stale {
		t.Fatal(o, err)
	}
	o.SHA256 = strings.Repeat("0", 64)
	if _, err := s.Download(ctx, o, io.Discard); !errors.Is(err, ErrChecksum) {
		t.Fatal(err)
	}
	o.SHA256 = ""
	if sum, err := s.Download(ctx, o, io.Discard); err != nil || sum != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Error(sum, err)
	}
}

func TestAbort(t *testing.T) {
	done := make(chan struct{}, 1)
	s := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "POST":
			fmt.Fprint(w, "<InitiateMultipartUploadResult><UploadId>unused</UploadId></InitiateMultipartUploadResult>")
		case "DELETE":
			done <- struct{}{}
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected %s", r.Method)
		}
	})
	rd, wr := io.Pipe()
	go func() { wr.Write([]byte("partial")); wr.CloseWithError(io.ErrUnexpectedEOF) }()
	if _, err := s.Upload(t.Context(), "x", rd); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	select {
	case <-done:
	default:
		t.Fatal("upload not aborted")
	}
}

func TestImmutableCatalog(t *testing.T) {
	data, err := os.ReadFile("../../../examples/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	s := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		k := strings.TrimPrefix(r.URL.Path, "/test-bucket/")
		switch r.Method {
		case "POST":
			if r.URL.Query().Has("uploads") {
				fmt.Fprint(w, "<InitiateMultipartUploadResult><UploadId>upload</UploadId></InitiateMultipartUploadResult>")
				return
			}
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("missing multipart precondition")
			}
			fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>"abc"</ETag></CompleteMultipartUploadResult>`)
		case "PUT":
			if r.URL.Query().Has("partNumber") {
				w.Header().Set("ETag", `"part"`)
				files[k] = "abc"
				return
			}
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("missing metadata precondition")
			}
			b, _ := io.ReadAll(r.Body)
			files[k] = string(b)
		case "GET", "HEAD":
			if p := r.URL.Query().Get("prefix"); p != "" {
				fmt.Fprint(w, "<ListBucketResult><IsTruncated>false</IsTruncated>")
				for key, f := range files {
					if strings.HasPrefix(key, p) {
						fmt.Fprintf(w, `<Contents><Key>%s</Key><ETag>"abc"</ETag><Size>%d</Size></Contents>`, key, len(f))
					}
				}
				fmt.Fprint(w, "</ListBucketResult>")
				return
			}
			f, ok := files[k]
			if !ok {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("Last-Modified", "Wed, 01 Jan 2020 00:00:00 GMT")
			w.Header().Set("ETag", `"abc"`)
			w.Header().Set("Content-Length", fmt.Sprint(len(f)))
			if r.Method == "GET" {
				fmt.Fprint(w, f)
			}
		case "DELETE":
			if r.Header.Get("If-Match") == "" {
				t.Error("unconditional delete")
			}
			delete(files, k)
			w.WriteHeader(204)
		}
	})
	ctx := t.Context()
	e, err := s.Publish(ctx, *m, strings.NewReader("abc"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LatestVerified(ctx, ""); !errors.Is(err, ErrNoVerifiedBackup) {
		t.Fatal(err)
	}
	r := report.Result{Version: 1, Operation: "verify", Success: true, Stage: "Checking", Summary: &report.Summary{}}
	if err := s.WriteReport(ctx, e, "ok", r, nil); err != nil {
		t.Fatal(err)
	}
	chosen, err := s.LatestVerified(ctx, m.PolicyUID)
	if err != nil || chosen.Key != e.Key {
		t.Fatal(err)
	}
	digest := "v1:" + strings.Repeat("a", 64)
	if _, err := s.LatestMatching(ctx, m.PolicyUID, digest); !errors.Is(err, ErrNoVerifiedBackup) {
		t.Fatal("legacy result matched strict selection", err)
	}
	r.ChecksDigest = digest
	if err := s.WriteReport(ctx, e, "strict", r, nil); err != nil {
		t.Fatal(err)
	}
	chosen, err = s.LatestMatching(ctx, m.PolicyUID, digest)
	if err != nil || chosen.Key != e.Key {
		t.Fatal(err)
	}
	if _, err := s.LatestMatching(ctx, m.PolicyUID, "v1:"+strings.Repeat("b", 64)); !errors.Is(err, ErrNoVerifiedBackup) {
		t.Fatal("changed rules matched", err)
	}
	foreign := e
	foreign.Manifest.PolicyUID = "unrelated"
	if err := s.WriteReport(ctx, foreign, "foreign", r, nil); !errors.Is(err, ErrChanged) {
		t.Fatalf("foreign receipt: %v", err)
	}
	replaced := e
	replaced.Object.ETag = "changed"
	if err := s.WriteReport(ctx, replaced, "changed", r, nil); !errors.Is(err, ErrChanged) {
		t.Fatalf("changed object: %v", err)
	}
	r.Success = false
	r.Reason = "CheckFailed"
	r.ChecksDigest = ""
	if err := s.WriteReport(ctx, e, "failed", r, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LatestVerified(ctx, ""); !errors.Is(err, ErrNoVerifiedBackup) {
		t.Fatal(err)
	}
	if _, err := s.LatestMatching(ctx, m.PolicyUID, digest); !errors.Is(err, ErrNoVerifiedBackup) {
		t.Fatal("superseded result matched", err)
	}
	if err := s.DeleteEntry(ctx, chosen); !errors.Is(err, ErrChanged) {
		t.Fatalf("new check should invalidate deletion, got %v", err)
	}
	chosen, err = s.Inspect(ctx, chosen.Key)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteEntry(ctx, chosen); err != nil {
		t.Fatal(err)
	}
}

func TestScope(t *testing.T) {
	s := Store{bucket: "test-bucket", prefix: "prefix/", readOnly: true}
	if _, err := s.Upload(context.Background(), "abc", nil); !errors.Is(err, ErrReadOnly) {
		t.Fatal(err)
	}
	if err := s.DeleteEntry(context.Background(), Entry{}); !errors.Is(err, ErrReadOnly) {
		t.Fatal(err)
	}
	for _, bad := range []string{"s3://bucket/../x", "s3://bucket/foo/%2e%2e/x", "s3://user@bucket/key", "http://host/key"} {
		if _, _, err := ParseURI(bad); err == nil {
			t.Error(bad)
		}
	}
	digest := strings.Repeat("a", 64)
	if _, err := parseSum(digest+"  other", "test"); err == nil {
		t.Fatal("wrong file accepted")
	}
	if _, err := parseSum(digest+" *test\n", "test"); err != nil {
		t.Fatal(err)
	}
}

func TestExternalVersionRequired(t *testing.T) {
	s := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "missing") {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Last-Modified", "Wed, 01 Jan 2020 00:00:00 GMT")
		w.Header().Set("ETag", `"abc"`)
		w.Header().Set("Content-Length", "3")
		w.Header().Set("x-amz-version-id", "null")
	})
	for _, key := range []string{"latest", "dataset/LATEST.dump", "latest.sql.gz"} {
		if _, err := s.External(t.Context(), key, ""); !errors.Is(err, ErrVersionRequired) {
			t.Errorf("%s: %v", key, err)
		}
	}
	if _, err := s.External(t.Context(), "missing/latest.dump", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("lost Stat error: %v", err)
	}
	if _, err := s.External(t.Context(), "archive", "null"); !errors.Is(err, ErrVersionRequired) {
		t.Fatal(err)
	}
	if _, err := s.External(t.Context(), "archive", ""); err != nil {
		t.Fatal(err)
	}
}

func TestIncompletePaginationFailsClosed(t *testing.T) {
	for _, body := range []string{
		"<ListBucketResult/>",
		"<ListBucketResult><IsTruncated>true</IsTruncated><NextContinuationToken>loop</NextContinuationToken></ListBucketResult>",
	} {
		s := testStore(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) })
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		_, err := s.List(ctx, "")
		if err == nil || ctx.Err() != nil {
			t.Errorf("incomplete listing accepted or looped: %v", err)
		}
		cancel()
	}
}

func TestEndpointNotInherited(t *testing.T) {
	t.Setenv("AWS_ENDPOINT_URL_S3", "http://localhost:9000")
	t.Setenv("AWS_CONFIG_FILE", os.DevNull)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", os.DevNull)
	s, err := New(t.Context(), Config{Region: "us-east-1", Bucket: "test-bucket"})
	if err != nil {
		t.Fatal(err)
	}
	if s.client.Options().BaseEndpoint != nil {
		t.Error("unexpected endpoint override")
	}
}

func TestMissingListedReceiptIsNotAnOrphanedDump(t *testing.T) {
	s := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `<ListBucketResult><IsTruncated>false</IsTruncated><Contents><Key>db/x/verifications/check.json</Key><ETag>"r"</ETag></Contents></ListBucketResult>`)
	})
	if err := s.reports(t.Context(), Entry{Key: "x/manifest.json"}, nil); !errors.Is(err, ErrChanged) {
		t.Fatalf("disappearing receipt should stop catalog selection: %v", err)
	}
}
