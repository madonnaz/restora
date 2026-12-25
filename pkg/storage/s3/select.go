package s3

import (
	"context"
	"encoding/hex"
	"errors"
	"path"
	"regexp"
	"strings"
	"time"
)

type SelectionStats struct {
	Scanned   int `json:"scanned"`
	Unmatched int `json:"unmatched"`
	TooYoung  int `json:"tooYoung"`
	Eligible  int `json:"eligible"`
}

type Selector struct {
	Match, ChecksumSuffix            string
	MinAge, MaxAge                   time.Duration
	ChecksumRequired, RequireVersion bool
}

// glob matches the complete relative path. Only an entire ** segment may
// consume slash separators. All other non-wildcard characters are literal.
func glob(pattern string) (*regexp.Regexp, error) {
	if !validKey(pattern) {
		return nil, ErrInvalidKey
	}
	var b strings.Builder
	b.WriteString("^")
	segs := strings.Split(pattern, "/")
	for i, seg := range segs {
		if seg == "**" {
			if i == len(segs)-1 {
				b.WriteString(".+")
			} else {
				b.WriteString("([^/]+/)*")
			}
			continue
		}
		for _, r := range seg {
			switch r {
			case '*':
				b.WriteString("[^/]*")
			case '?':
				b.WriteString("[^/]")
			default:
				b.WriteString(regexp.QuoteMeta(string(r)))
			}
		}
		if i < len(segs)-1 {
			b.WriteByte('/')
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// External pins the version returned by HeadObject for a direct external
// object. The S3 null version is mutable and cannot pin a rolling key.
func (s *Store) External(ctx context.Context, key, id string) (Object, error) {
	if id == "null" {
		return Object{}, ErrVersionRequired
	}
	o, err := s.Stat(ctx, key, id)
	if err != nil {
		return Object{}, err
	}
	base := strings.ToLower(path.Base(key))
	if (base == "latest" || strings.HasPrefix(base, "latest.")) && version(o.VersionID) == nil {
		return Object{}, ErrVersionRequired
	}
	return o, nil
}

func (s *Store) Select(ctx context.Context, q Selector) (Object, error) {
	return s.SelectWithStats(ctx, q, &SelectionStats{})
}

// SelectWithStats counts candidates without retaining their keys.
func (s *Store) SelectWithStats(ctx context.Context, q Selector, stats *SelectionStats) (Object, error) {
	*stats = SelectionStats{}
	now := time.Now().UTC()
	if q.MinAge < 0 || q.MaxAge < 0 || q.MaxAge > 0 && q.MinAge > q.MaxAge {
		return Object{}, errors.New("invalid age range")
	}
	re, err := glob(q.Match)
	if err != nil {
		return Object{}, err
	}
	var chosen Object
	key := q.Match
	if strings.ContainsAny(key, "*?") {
		err = s.walk(ctx, "", func(o Object) error {
			stats.Scanned++
			if !re.MatchString(o.Key) {
				stats.Unmatched++
				return nil
			}
			if o.LastModified.IsZero() || o.ETag == "" {
				return ErrChanged
			}
			if now.Sub(o.LastModified) < q.MinAge {
				stats.TooYoung++
				return nil
			}
			stats.Eligible++
			if o.LastModified.After(chosen.LastModified) || o.LastModified.Equal(chosen.LastModified) && o.Key > chosen.Key {
				chosen = o
			}
			return nil
		})
		if err != nil {
			return Object{}, err
		}
		if chosen.Key == "" {
			return Object{}, ErrNotFound
		}
		key = chosen.Key
	}
	o, err := s.External(ctx, key, "")
	if err != nil {
		return Object{}, err
	}
	if chosen.Key == "" {
		stats.Scanned = 1
		if now.Sub(o.LastModified) < q.MinAge {
			stats.TooYoung = 1
		} else {
			stats.Eligible = 1
		}
	}
	// ListObjectsV2 JSON/XML may include milliseconds, while HeadObject uses HTTP-date.
	if chosen.Key != "" && (o.ETag != chosen.ETag || o.Size != chosen.Size || !o.LastModified.Truncate(time.Second).Equal(chosen.LastModified.Truncate(time.Second))) {
		return Object{}, ErrChanged
	}
	if now.Sub(o.LastModified) < q.MinAge {
		return Object{}, ErrNotFound
	}
	if version(o.VersionID) == nil && q.RequireVersion {
		return Object{}, ErrVersionRequired
	}
	o.Stale = q.MaxAge > 0 && now.Sub(o.LastModified) > q.MaxAge
	if q.ChecksumRequired && q.ChecksumSuffix == "" {
		q.ChecksumSuffix = ".sha256"
	}
	if q.ChecksumSuffix != "" {
		if strings.Contains(q.ChecksumSuffix, "/") {
			return Object{}, ErrInvalidKey
		}
		ref, err := s.Stat(ctx, key+q.ChecksumSuffix, "")
		if errors.Is(err, ErrNotFound) {
			if q.ChecksumRequired {
				return Object{}, ErrChecksumNotFound
			}
			return o, nil
		}
		if err != nil {
			return Object{}, err
		}
		data, err := s.read(ctx, ref, 4096)
		if err != nil {
			return Object{}, err
		}
		o.SHA256, err = parseSum(string(data), path.Base(key))
		if err != nil {
			return Object{}, err
		}
		o.ChecksumRef = &ref
	}
	return o, nil
}

func parseSum(data, name string) (string, error) {
	data = strings.TrimSpace(data)
	if len(data) < 64 || strings.ContainsAny(data, "\r\n") {
		return "", ErrChecksum
	}
	if len(data) > 64 {
		if data[64] != ' ' && data[64] != '\t' {
			return "", ErrChecksum
		}
		if strings.TrimPrefix(strings.TrimSpace(data[64:]), "*") != name {
			return "", ErrChecksum
		}
	}
	if _, err := hex.DecodeString(data[:64]); err != nil {
		return "", ErrChecksum
	}
	return strings.ToLower(data[:64]), nil
}
