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
	// Track decompressed names as two encodings can otherwise overwrite one file.
	type fileState struct {
		path   string
		offset uint64
		closed bool
	}
	files := map[string]fileState{}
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
		dest := path
		if path != "xtrabackup_checkpoints" {
			if !strings.HasSuffix(path, ".zst") && !strings.HasSuffix(path, ".lz4") {
				return errStream
			}
			dest = path[:len(path)-4]
		}
		if !fs.ValidPath(dest) || dest == "." || strings.HasSuffix(dest, ".zst") || strings.HasSuffix(dest, ".lz4") {
			return errStream
		}
		if !fs.ValidPath(path) || path == "." || strings.ContainsAny(path, "\\\x00\r\n") {
			return errStream
		}
		state, seen := files[dest]
		if state.closed || (seen && state.path != path) || (!seen && len(files) >= 1000000) {
			return errStream
		}
		switch h[9] {
		case 'E':
			if !seen {
				return errStream
			}
			state.closed = true
		case 'P':
			var p [20]byte
			if _, err := io.ReadFull(in, p[:]); err != nil || binary.LittleEndian.Uint64(p[8:]) != state.offset {
				return errStream
			}
			size := binary.LittleEndian.Uint64(p[:])
			if size > 1<<30 {
				return errStream
			}
			if _, err := io.CopyN(io.Discard, in, int64(size)); err != nil {
				return errStream
			}
			state.path = path
			state.offset += size
		default:
			return errStream
		}
		files[dest] = state
	}
	if len(files) == 0 {
		return errStream
	}
	for _, state := range files {
		if !state.closed {
			return errStream
		}
	}
	return nil
}
