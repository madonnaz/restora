package standalone

import (
	"fmt"
	"io"
	"os"
	"time"
)

// A writer observes streamed bytes without buffering the archive. For xbcloud
// the listed size is only the inventory, so no total is advertised.
type progressWriter struct {
	label        string
	count, total int64
	last         time.Time
	out          io.Writer
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.count += int64(len(b))
	if time.Since(p.last) >= 2*time.Second || p.count == p.total {
		p.last = time.Now()
		if p.total > 0 {
			fmt.Fprintf(p.out, "%s %d / %d bytes\n", p.label, p.count, p.total)
		} else {
			fmt.Fprintf(p.out, "%s %d bytes\n", p.label, p.count)
		}
	}
	return len(b), nil
}
func (o options) meter(label string, size int64) io.Writer {
	if o.format == "xbcloud" {
		size = 0
	}
	return &progressWriter{label: label, total: size, out: os.Stderr}
}
