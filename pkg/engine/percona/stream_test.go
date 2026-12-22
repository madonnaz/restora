package percona

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestCompressedFraming(t *testing.T) {
	frame := func(path string, kind byte, offset uint64) []byte {
		b := append([]byte("XBSTCK01\x00"), kind)
		b = binary.LittleEndian.AppendUint32(b, uint32(len(path)))
		b = append(b, path...)
		if kind == 'P' {
			b = binary.LittleEndian.AppendUint64(b, 1)
			b = binary.LittleEndian.AppendUint64(b, offset)
			b = append(b, 0, 0, 0, 0, 1)
		}
		return b
	}
	stream := func(path string) []byte { return append(frame(path, 'P', 0), frame(path, 'E', 0)...) }
	for _, name := range []string{"shop/orders.ibd.zst", "data.ibd.lz4", "xtrabackup_checkpoints"} {
		if validate(bytes.NewReader(stream(name))) != nil {
			t.Fatal(name)
		}
	}
	for _, bad := range [][]byte{
		append(stream("data.ibd.zst"), stream("data.ibd.lz4")...),
		append(stream("xtrabackup_checkpoints"), stream("xtrabackup_checkpoints.zst")...),
		append(frame("data.ibd.zst", 'P', 0), frame("data.ibd.lz4", 'E', 0)...),
		nil, stream("x/...lz4.zst"), stream("../bad.zst"), stream("x/...zst"), stream("/tmp/bad.zst"), stream("a.xbcrypt"), frame("a.zst", 'P', 0), frame("a.zst", 'E', 0), frame("a.zst", 'P', 1), append(stream("a.zst"), stream("a.zst")...), append(stream("a.zst"), 1)} {
		if validate(bytes.NewReader(bad)) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestCompatibility(t *testing.T) {
	info := map[string]string{"server_version": "8.0.36-28", "tool_version": "8.0.35-36", "incremental": "N", "partial": "N", "encrypted": "N", "format": "xbstream", "compressed": "compressed"}
	cp := map[string]string{"backup_type": "full-backuped", "from_lsn": "0"}
	if !compatible(info, cp) {
		t.Fatal("reference backup rejected")
	}
	for k, v := range map[string]string{"server_version": "8.4.0", "tool_version": "8.4.1", "incremental": "Y", "partial": "Y", "encrypted": "Y", "compressed": "N"} {
		old := info[k]
		info[k] = v
		if compatible(info, cp) {
			t.Error(k)
		}
		info[k] = old
	}
	cp["from_lsn"] = "100"
	if compatible(info, cp) {
		t.Error("accepted incremental checkpoint")
	}
}

func TestStartupLog(t *testing.T) {
	var log startupLog
	log.Write([]byte("[ERROR] [MY-01"))
	log.Write([]byte("2345] private text"))
	log.Write(make([]byte, 16384))
	if log.buf.Len() != 8192 || log.failure() != ServerError("012345") {
		t.Fatal("expected only the first numeric code")
	}
}
