// Package percona verifies full physical XtraBackup 8.0 backups offline.
package percona

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"strings"
)

var errStream = errors.New("invalid xbstream")

// Check the compressed payload and EOF framing before handing paths to
// xbstream. Only ordinary payload chunks from compressed streams are supported.
func validate(r io.Reader) error {
	in := bufio.NewReaderSize(r, 128<<10)
	offsets := map[string]uint64{}
	for {
		var h [14]byte
		if _, err := io.ReadFull(in, h[:]); err == io.EOF {
			break
		} else if err != nil || string(h[:8]) != "XBSTCK01" || h[8] != 0 {
			return errStream
		}
		n := binary.LittleEndian.Uint32(h[10:])
		if n == 0 || n > 1024 {
			return errStream
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(in, b); err != nil {
			return errStream
		}
		path := string(b)
		dest := strings.TrimSuffix(strings.TrimSuffix(path, ".zst"), ".lz4")
		if !fs.ValidPath(dest) || dest == "." {
			return errStream
		}
		if !fs.ValidPath(path) || path == "." || strings.ContainsAny(path, "\\\x00\r\n") || (path != "xtrabackup_checkpoints" && !strings.HasSuffix(path, ".zst") && !strings.HasSuffix(path, ".lz4")) {
			return errStream
		}
		off, seen := offsets[path]
		if off == ^uint64(0) || len(offsets) > 1000000 {
			return errStream
		}
		switch h[9] {
		case 'E':
			if !seen {
				return errStream
			}
			offsets[path] = ^uint64(0)
		case 'P':
			var p [20]byte
			if _, err := io.ReadFull(in, p[:]); err != nil || binary.LittleEndian.Uint64(p[8:]) != off {
				return errStream
			}
			size := binary.LittleEndian.Uint64(p[:])
			if size > 1<<30 {
				return errStream
			}
			if _, err := io.CopyN(io.Discard, in, int64(size)); err != nil {
				return errStream
			}
			offsets[path] = off + size
		default:
			return errStream
		}
	}
	if len(offsets) == 0 {
		return errStream
	}
	for _, off := range offsets {
		if off != ^uint64(0) {
			return errStream
		}
	}
	return nil
}
