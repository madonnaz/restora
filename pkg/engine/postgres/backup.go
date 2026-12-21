package postgres

import (
	"context"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/madonnaz/restora/pkg/manifest"
)

func NormalizeDump(d manifest.Dump) (manifest.Dump, error) {
	if d.LockWaitTimeout == "" {
		d.LockWaitTimeout = "30s"
	}
	if t, err := time.ParseDuration(d.LockWaitTimeout); err != nil || t < time.Millisecond {
		return d, invalid
	}
	if len(d.IncludeSchemas) > 0 && len(d.ExcludeSchemas) > 0 {
		return d, invalid
	}
	d.Scope = "full"
	if len(d.IncludeSchemas)+len(d.ExcludeSchemas)+len(d.ExcludeTables)+len(d.ExcludeTableData) > 0 {
		d.Scope = "partial"
	}
	comp := &d.Compression
	if comp.Algorithm == "" {
		comp.Algorithm = "zstd"
	}
	if comp.Level != nil {
		level := *comp.Level
		if comp.Algorithm == "gzip" && (level < -1 || level == 0 || level > 9) || comp.Algorithm == "lz4" && (level < 0 || level > 12) || comp.Algorithm == "zstd" && (level < -131072 || level > 22) {
			return d, invalid
		}
	}
	switch comp.Algorithm {
	case "zstd":
		if comp.Level == nil {
			n := 3
			comp.Level = &n
		}
	case "gzip", "lz4":
	case "none":
		if comp.Level != nil {
			return d, invalid
		}
	default:
		return d, invalid
	}
	return d, nil
}

func ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func dumpArgs(d manifest.Dump) ([]string, error) {
	d, err := NormalizeDump(d)
	if err != nil {
		return nil, err
	}
	method := d.Compression.Algorithm
	if d.Compression.Level != nil {
		method += ":" + strconv.Itoa(*d.Compression.Level)
	}
	wait, _ := time.ParseDuration(d.LockWaitTimeout)
	args := []string{"-Fc", "-w", "--compress=" + method, "--lock-wait-timeout=" + strconv.FormatInt(wait.Milliseconds(), 10) + "ms"}
	for _, f := range []struct {
		flag  string
		names []string
		table bool
	}{
		{"--schema", d.IncludeSchemas, false}, {"--exclude-schema", d.ExcludeSchemas, false},
		{"--exclude-table", d.ExcludeTables, true}, {"--exclude-table-data", d.ExcludeTableData, true},
	} {
		for _, name := range f.names {
			if name == "" || strings.ContainsAny(name, "\r\n\x00") {
				return nil, invalid
			}
			pattern := ident(name)
			if f.table {
				schema, table, ok := strings.Cut(name, ".")
				if !ok || schema == "" || table == "" || strings.Contains(table, ".") || strings.Contains(schema, "*") {
					return nil, invalid
				}
				// Only unquote '*' in table patterns; all other pg_dump metacharacters stay literal.
				pieces := strings.Split(table, "*")
				for i, v := range pieces {
					if v != "" {
						pieces[i] = ident(v)
					}
				}
				pattern = ident(schema) + "." + strings.Join(pieces, "*")
			}
			args = append(args, f.flag+"="+pattern)
		}
	}
	return args, nil
}

func (c Config) Backup(ctx context.Context, dst io.Writer) error {
	args, err := dumpArgs(c.Dump)
	if err != nil || dst == nil {
		return invalid
	}
	db, err := c.Discover(ctx)
	if err != nil {
		return err
	}
	if err = c.checkBinary(ctx, "pg_dump", db.Version); err != nil {
		return err
	}
	conn, err := c.connection()
	if err != nil {
		return err
	}
	if c.snapshot != nil {
		args = append(args, "--snapshot="+c.snapshot.id)
	}
	return run(c.command(ctx, conn.env, "pg_dump", args...), nil, dst, "DumpFailed")
}
