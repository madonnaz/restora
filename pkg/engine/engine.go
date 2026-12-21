// Package engine defines the boundary between the runner and database tools.
package engine

import (
	"context"
	"io"
)

type Format string

const (
	PostgresCustom Format = "pg_dump_custom"
	PostgresPlain  Format = "pg_dump_plain"
)

// An Engine is bound to an engine version and connection configuration.
// The caller supplies streams after storage and integrity checks.
type Engine interface {
	Backup(ctx context.Context, dst io.Writer) error
	Restore(ctx context.Context, src io.Reader, format Format) error
	StartSandbox(ctx context.Context) (Sandbox, error)
}

type Sandbox interface {
	Restore(ctx context.Context, src io.Reader, format Format) error
	Check(ctx context.Context, query string) (Scalar, error)
	Close(ctx context.Context) error
}

// Scalar is a single boolean or integer. NULL and other shapes are errors.
type Scalar struct {
	Boolean *bool
	Integer *int64
}
