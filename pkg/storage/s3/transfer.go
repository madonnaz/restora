package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// Download writes the original bytes. Callers must discard the output on any
// error and must wait for success before extracting or restoring it.
func (s *Store) Download(ctx context.Context, o Object, w io.Writer) (string, error) {
	if !validKey(o.Key) {
		return "", ErrInvalidKey
	}
	if o.ETag == "" && version(o.VersionID) == nil {
		return "", ErrChanged
	}
	in := &sdk.GetObjectInput{Bucket: &s.bucket, Key: aws.String(s.prefix + o.Key), VersionId: version(o.VersionID)}
	if o.ETag != "" {
		in.IfMatch = &o.ETag
	}
	res, err := s.client.GetObject(ctx, in)
	if err != nil {
		return "", normalize(err)
	}
	defer res.Body.Close()
	if version(o.VersionID) != nil && o.VersionID != aws.ToString(res.VersionId) || o.ETag != "" && o.ETag != aws.ToString(res.ETag) || aws.ToInt64(res.ContentLength) != o.Size {
		return "", ErrChanged
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), res.Body)
	if err != nil {
		return "", err
	}
	if n != o.Size {
		return "", ErrChanged
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if o.SHA256 != "" && !strings.EqualFold(o.SHA256, sum) {
		return "", ErrChecksum
	}
	return sum, nil
}

func (s *Store) read(ctx context.Context, o Object, maxSize int64) ([]byte, error) {
	if o.Size < 1 || o.Size > maxSize {
		return nil, errors.New("invalid S3 metadata size")
	}
	var b bytes.Buffer
	_, err := s.Download(ctx, o, &b)
	return b.Bytes(), err
}

func (s *Store) put(ctx context.Context, key string, data []byte) error {
	if s.readOnly {
		return ErrReadOnly
	}
	if !validKey(key) {
		return ErrInvalidKey
	}
	_, err := s.client.PutObject(ctx, &sdk.PutObjectInput{Bucket: &s.bucket, Key: aws.String(s.prefix + key), Body: bytes.NewReader(data), IfNoneMatch: aws.String("*"), ContentType: aws.String("application/json")})
	return normalize(err)
}

// Upload keeps only one part in memory. An upstream error, including a failed
// pg_dump delivered by CloseWithError, must abort the upload before commit.
func (s *Store) Upload(ctx context.Context, key string, r io.Reader) (Object, error) {
	if s.readOnly {
		return Object{}, ErrReadOnly
	}
	if !validKey(key) {
		return Object{}, ErrInvalidKey
	}
	full := s.prefix + key
	init, err := s.client.CreateMultipartUpload(ctx, &sdk.CreateMultipartUploadInput{Bucket: &s.bucket, Key: &full})
	if err != nil {
		return Object{}, err
	}
	done := false
	defer func() {
		if !done {
			clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			_, _ = s.client.AbortMultipartUpload(clean, &sdk.AbortMultipartUploadInput{Bucket: &s.bucket, Key: &full, UploadId: init.UploadId})
		}
	}()
	var parts []types.CompletedPart
	var size int64
	h := sha256.New()
	buf := make([]byte, 16<<20)
	for {
		if err := ctx.Err(); err != nil {
			return Object{}, err
		}
		// Read manually: io.ReadFull would turn premature EOF into an apparently
		// successful final part, even if the producer returned io.ErrUnexpectedEOF.
		n := 0
		for n < len(buf) {
			m, e := r.Read(buf[n:])
			n += m
			if e == io.EOF {
				break
			}
			if e != nil {
				return Object{}, e
			}
			if m == 0 {
				return Object{}, io.ErrNoProgress
			}
		}
		if n == 0 {
			break
		}
		if len(parts) >= 10000 {
			return Object{}, errors.New("S3 multipart limit exceeded")
		}
		pn := int32(len(parts) + 1)
		part, err := s.client.UploadPart(ctx, &sdk.UploadPartInput{Bucket: &s.bucket, Key: &full, UploadId: init.UploadId, PartNumber: &pn, Body: bytes.NewReader(buf[:n])})
		if err != nil {
			return Object{}, err
		}
		h.Write(buf[:n])
		size += int64(n)
		parts = append(parts, types.CompletedPart{PartNumber: &pn, ETag: part.ETag, ChecksumCRC32: part.ChecksumCRC32, ChecksumCRC32C: part.ChecksumCRC32C, ChecksumSHA1: part.ChecksumSHA1, ChecksumSHA256: part.ChecksumSHA256})
		if n < len(buf) {
			break
		}
	}
	if size == 0 {
		return Object{}, errors.New("empty backup")
	}
	out, err := s.client.CompleteMultipartUpload(ctx, &sdk.CompleteMultipartUploadInput{Bucket: &s.bucket, Key: &full, UploadId: init.UploadId, IfNoneMatch: aws.String("*"), MultipartUpload: &types.CompletedMultipartUpload{Parts: parts}})
	if err != nil {
		return Object{}, normalize(err)
	}
	done = true
	obj, err := s.Stat(ctx, key, aws.ToString(out.VersionId))
	if err != nil {
		return Object{}, err
	}
	if obj.Size != size || obj.ETag != aws.ToString(out.ETag) {
		return Object{}, ErrChanged
	}
	obj.SHA256 = hex.EncodeToString(h.Sum(nil))
	return obj, nil
}
