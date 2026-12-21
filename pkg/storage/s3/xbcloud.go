package s3

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5" // xbcloud --md5 inventory format, not a trust anchor
	"crypto/sha256"
	"encoding/hex"
	"io"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

type chunk struct {
	key, checksum string
	object        Object
}

// The final inventory is the publication marker, not a timestamp heuristic.
func inventory(key string, data []byte) ([]chunk, error) {
	root, ok := strings.CutSuffix(key, ".md5")
	if !ok || !validKey(root) {
		return nil, ErrInvalidKey
	}
	var chunks []chunk
	scan := bufio.NewScanner(bytes.NewReader(data))
	for scan.Scan() {
		hash, name, ok := strings.Cut(scan.Text(), "  ")
		_, err := hex.DecodeString(hash)
		if !ok || len(hash) != 32 || err != nil || !validKey(name) || !validKey(root+"/"+name) || len(chunks) >= 500000 {
			return nil, ErrChecksum
		}
		chunks = append(chunks, chunk{key: root + "/" + name, checksum: strings.ToLower(hash)})
	}
	if scan.Err() != nil || len(chunks) == 0 {
		return nil, ErrChecksum
	}
	sort.Slice(chunks, func(i, j int) bool { return chunks[i].key < chunks[j].key })
	var previous string
	var next uint64
	for _, c := range chunks {
		i := strings.LastIndexByte(c.key, '.')
		if i <= len(root)+1 || len(c.key)-i != 21 {
			return nil, ErrChecksum
		}
		if previous != c.key[:i] {
			previous = c.key[:i]
			next = 0
		}
		seq, err := strconv.ParseUint(c.key[i+1:], 10, 64)
		if err != nil || seq != next {
			return nil, ErrChecksum
		}
		next++
	}
	return chunks, nil
}

func (s *Store) DownloadExternal(ctx context.Context, o Object, format string, w io.Writer) (string, error) {
	if format != "xbcloud" {
		return s.Download(ctx, o, w)
	}
	data, err := s.read(ctx, o, 64<<20)
	if err != nil {
		return "", err
	}
	chunks, err := inventory(o.Key, data)
	if err != nil {
		return "", err
	}
	prefix := strings.TrimSuffix(o.Key, ".md5") + "/"
	snapshot := func(recheck bool) error {
		i := 0
		err := s.walk(ctx, prefix, func(obj Object) error {
			if i >= len(chunks) || chunks[i].key != obj.Key || obj.Size <= 0 || obj.ETag == "" || obj.LastModified.IsZero() || obj.LastModified.Truncate(time.Second).After(o.LastModified.Truncate(time.Second)) {
				return ErrChanged
			}
			if recheck && !reflect.DeepEqual(chunks[i].object, obj) {
				return ErrChanged
			}
			chunks[i].object = obj
			i++
			return nil
		})
		if err != nil {
			return err
		}
		if i != len(chunks) {
			return ErrChanged
		}
		return nil
	}
	if err = snapshot(false); err != nil {
		return "", err
	}
	for _, part := range chunks {
		h := md5.New()
		if _, err = s.Download(ctx, part.object, io.MultiWriter(w, h)); err != nil {
			return "", err
		}
		if hex.EncodeToString(h.Sum(nil)) != part.checksum {
			return "", ErrChecksum
		}
	}
	if err = snapshot(true); err != nil {
		return "", err
	}
	current, err := s.Stat(ctx, o.Key, o.VersionID)
	if err != nil {
		return "", err
	}
	if current.ETag != o.ETag || current.Size != o.Size || !current.LastModified.Truncate(time.Second).Equal(o.LastModified.Truncate(time.Second)) {
		return "", ErrChanged
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
