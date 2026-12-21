// Package s3 binds a Restora catalog to a bucket and a fixed prefix.
// Key arguments, including those returned by List, are relative to that prefix.
package s3

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/feature/ec2/imds"
	sdk "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
)

var (
	ErrReadOnly         = errors.New("ReadOnlyStorage")
	ErrInvalidKey       = errors.New("InvalidObjectKey")
	ErrNotFound         = errors.New("NoMatchingArtifact")
	ErrChanged          = errors.New("ArtifactChanged")
	ErrChecksumNotFound = errors.New("ChecksumNotFound")
	ErrChecksum         = errors.New("ChecksumMismatch")
	ErrVersionRequired  = errors.New("VersionRequired")
	ErrNoVerifiedBackup = errors.New("NoVerifiedBackup")
	ErrAmbiguousPolicy  = errors.New("PolicyUIDRequired")
)

type Config struct {
	Bucket, Region, Endpoint, Prefix           string
	RoleARN, ExternalID, SessionName           string
	ForcePathStyle, ReadOnly, WorkloadIdentity bool
	CA                                         []byte
}

type Store struct {
	client         *sdk.Client
	bucket, prefix string
	readOnly       bool
}

type Object struct {
	Key          string    `json:"key"`
	VersionID    string    `json:"versionId,omitempty"`
	ETag         string    `json:"etag"`
	SHA256       string    `json:"sha256,omitempty"`
	Size         int64     `json:"sizeBytes"`
	LastModified time.Time `json:"lastModified"`
	Stale        bool      `json:"stale,omitempty"`
	ChecksumRef  *Object   `json:"checksumRef,omitempty"`
}

func validKey(key string) bool {
	if len(key) > 1024 || strings.ContainsAny(key, "\\") || strings.IndexFunc(key, unicode.IsControl) >= 0 {
		return false
	}
	for seg := range strings.SplitSeq(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func validBucket(b string) bool { return validKey(b) && !strings.ContainsAny(b, " /@:?#") }

func ParseURI(uri string) (bucket, key string, err error) {
	u, e := url.Parse(uri)
	if e != nil || u.Scheme != "s3" || u.User != nil || !validBucket(u.Host) || u.RawQuery != "" || u.Fragment != "" {
		return "", "", ErrInvalidKey
	}
	k := strings.TrimPrefix(u.Path, "/")
	if k != "" && !validKey(strings.TrimSuffix(k, "/")) {
		return "", "", ErrInvalidKey
	}
	return u.Host, k, nil
}

func (s *Store) URI(key string) string {
	return (&url.URL{Scheme: "s3", Host: s.bucket, Path: "/" + s.prefix + key}).String()
}

func New(ctx context.Context, c Config) (*Store, error) {
	if !validBucket(c.Bucket) {
		return nil, ErrInvalidKey
	}
	if c.Prefix != "" {
		p := strings.TrimSuffix(c.Prefix, "/")
		if !validKey(p) {
			return nil, ErrInvalidKey
		}
		c.Prefix = p + "/"
	}
	if c.Endpoint != "" {
		u, err := url.Parse(c.Endpoint)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("invalid HTTPS endpoint")
		}
	}
	if c.WorkloadIdentity && (os.Getenv("AWS_ACCESS_KEY_ID") != "" || ((os.Getenv("AWS_WEB_IDENTITY_TOKEN_FILE") == "" || os.Getenv("AWS_ROLE_ARN") == "") && os.Getenv("AWS_CONTAINER_CREDENTIALS_FULL_URI") == "")) {
		return nil, errors.New("workload identity required")
	}
	opts := []func(*config.LoadOptions) error{config.WithEC2IMDSClientEnableState(imds.ClientDisabled)}
	if c.Region != "" {
		opts = append(opts, config.WithRegion(c.Region))
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, err
	}
	if cfg.Region == "" {
		return nil, errors.New("missing AWS region")
	}
	if c.RoleARN != "" {
		p := stscreds.NewAssumeRoleProvider(sts.NewFromConfig(cfg), c.RoleARN, func(o *stscreds.AssumeRoleOptions) {
			if c.SessionName != "" {
				o.RoleSessionName = c.SessionName
			}
			if c.ExternalID != "" {
				o.ExternalID = aws.String(c.ExternalID)
			}
		})
		cfg.Credentials = aws.NewCredentialsCache(p)
	}
	// A custom storage CA must not affect identity provider connections.
	if c.CA != nil {
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(c.CA) {
			return nil, errors.New("invalid S3 CA")
		}
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
		cfg.HTTPClient = &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	client := sdk.NewFromConfig(cfg, func(o *sdk.Options) {
		// Do not let an inherited AWS endpoint override the configured destination.
		o.BaseEndpoint = nil
		o.UsePathStyle = c.ForcePathStyle
		if c.Endpoint != "" {
			o.BaseEndpoint = aws.String(c.Endpoint)
			// Not every compatible endpoint speaks aws-chunked trailers.
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		}
	})
	return &Store{client: client, bucket: c.Bucket, prefix: c.Prefix, readOnly: c.ReadOnly}, nil
}

func (s *Store) Probe(ctx context.Context) error {
	_, err := s.client.ListObjectsV2(ctx, &sdk.ListObjectsV2Input{Bucket: &s.bucket, Prefix: &s.prefix, MaxKeys: aws.Int32(1)})
	return err
}

func normalize(err error) error {
	var e smithy.APIError
	if errors.As(err, &e) {
		switch e.ErrorCode() {
		case "NoSuchKey", "NoSuchVersion", "NotFound":
			return ErrNotFound
		case "PreconditionFailed":
			return ErrChanged
		}
	}
	return err
}

func version(id string) *string {
	if id == "" || id == "null" {
		return nil
	}
	return &id
}

func (s *Store) Stat(ctx context.Context, key, id string) (Object, error) {
	if !validKey(key) {
		return Object{}, ErrInvalidKey
	}
	h, err := s.client.HeadObject(ctx, &sdk.HeadObjectInput{Bucket: &s.bucket, Key: aws.String(s.prefix + key), VersionId: version(id)})
	if err != nil {
		return Object{}, normalize(err)
	}
	o := Object{Key: key, VersionID: aws.ToString(h.VersionId), LastModified: aws.ToTime(h.LastModified), ETag: aws.ToString(h.ETag), Size: aws.ToInt64(h.ContentLength)}
	if o.ETag == "" || h.ContentLength == nil || o.LastModified.IsZero() || version(id) != nil && o.VersionID != id {
		return Object{}, ErrChanged
	}
	return o, nil
}

// walk reads every page. The caller must discard any partial result on error.
func (s *Store) walk(ctx context.Context, prefix string, visit func(Object) error) error {
	full := s.prefix + prefix
	p := sdk.NewListObjectsV2Paginator(s.client, &sdk.ListObjectsV2Input{Bucket: &s.bucket, Prefix: &full})
	seen := make(map[string]bool)
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return err
		}
		if page.IsTruncated == nil {
			return errors.New("incomplete S3 listing")
		}
		if *page.IsTruncated {
			token := aws.ToString(page.NextContinuationToken)
			if token == "" || seen[token] {
				return errors.New("incomplete S3 listing")
			}
			seen[token] = true
		}
		for _, v := range page.Contents {
			k := aws.ToString(v.Key)
			if !strings.HasPrefix(k, full) {
				return ErrInvalidKey
			}
			key := strings.TrimPrefix(k, s.prefix)
			if strings.HasSuffix(key, "/") {
				continue
			}
			if !validKey(key) {
				continue
			}
			if err := visit(Object{Key: key, LastModified: aws.ToTime(v.LastModified), ETag: aws.ToString(v.ETag), Size: aws.ToInt64(v.Size)}); err != nil {
				return err
			}
		}
	}
	return nil
}
