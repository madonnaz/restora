//go:build !linux

package percona

import "context"

// Non-Linux runners reject sandbox execution before reaching the guard.
func Guard(ctx context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(ctx) }
