package percona

import (
	"context"
	"time"

	"golang.org/x/sys/unix"
)

// Stop before the extraction or prepare process consumes the filesystem.
// This is an emergency reserve. Use a volume quota for a hard limit.
func Guard(ctx context.Context) (context.Context, context.CancelFunc) {
	run, cancel := context.WithCancelCause(ctx)
	check := func() {
		var st unix.Statfs_t
		if unix.Statfs("/var/lib/mysql", &st) != nil || st.Bavail*uint64(st.Bsize) < 256<<20 {
			cancel(ErrSpace)
		}
	}
	check()
	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-run.Done():
				return
			case <-ticker.C:
				check()
			}
		}
	}()
	return run, func() { cancel(nil) }
}
