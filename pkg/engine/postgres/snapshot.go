package postgres

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/madonnaz/restora/pkg/manifest"
)

// Keep the exporting transaction open until pg_dump has imported its snapshot.
// All identifiers are returned as JSON, never interpolated into a psql script.
const catalogSQL = `BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL search_path=pg_catalog;
SELECT pg_export_snapshot();
SELECT json_build_array(n.nspname, c.relname)
FROM pg_namespace n LEFT JOIN pg_class c
ON c.relnamespace=n.oid AND c.relkind IN ('r','p','m','v','S','f')
WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
ORDER BY n.nspname COLLATE "C", c.relname COLLATE "C" NULLS FIRST;
SELECT 'done';
`

type exportedSnapshot struct {
	id    string
	close func()
}

func (c Config) CloseSnapshot() {
	if c.snapshot != nil {
		c.snapshot.close()
	}
}

func (c *Config) ResolveDump(ctx context.Context) (manifest.Dump, error) {
	d, err := NormalizeDump(c.Dump)
	d.Resolved = manifest.Resolved{}
	if err != nil || c.snapshot != nil {
		return d, invalid
	}
	if d.Scope == "full" {
		return d, nil
	}
	if _, err = dumpArgs(d); err != nil {
		return d, err
	}
	conn, err := c.connection()
	if err != nil {
		return d, err
	}
	return c.exportSnapshot(ctx, conn.env, d)
}

func patterns(names []string) map[string][]*regexp.Regexp {
	result := map[string][]*regexp.Regexp{}
	for _, name := range names {
		schema, pattern, _ := strings.Cut(name, ".")
		expr := "(?s)^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$"
		result[schema] = append(result[schema], regexp.MustCompile(expr))
	}
	return result
}

func (c *Config) exportSnapshot(ctx context.Context, env []string, d manifest.Dump) (manifest.Dump, error) {
	const failed = failure("SnapshotFailed")
	cmd := c.command(ctx, env, "psql", "-X", "-qAtw", "-v", "ON_ERROR_STOP=1", "-f", "-")
	in, err := cmd.StdinPipe()
	if err != nil {
		return d, failed
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return d, failed
	}
	if err = cmd.Start(); err != nil {
		return d, failed
	}
	closeSnapshot := sync.OnceFunc(func() { in.Close(); out.Close(); _ = cmd.Wait() })
	defer func() {
		if c.snapshot == nil {
			closeSnapshot()
		}
	}()
	if _, err = io.WriteString(in, catalogSQL); err != nil {
		return d, failed
	}
	scan := bufio.NewScanner(out)
	if !scan.Scan() || !regexp.MustCompile(`^[A-Fa-f0-9]+-[A-Fa-f0-9]+-[0-9]+$`).MatchString(scan.Text()) {
		return d, failed
	}
	id := scan.Text()
	exclude, skip := patterns(d.ExcludeTables), patterns(d.ExcludeTableData)
	var prev string
	for scan.Scan() {
		if scan.Text() == "done" {
			c.snapshot = &exportedSnapshot{id, closeSnapshot}
			return d, nil
		}
		var names [2]string
		if json.Unmarshal(scan.Bytes(), &names) != nil || names[0] == "" {
			return d, failed
		}
		schema, name := names[0], names[1]
		if slices.Contains(d.ExcludeSchemas, schema) || len(d.IncludeSchemas) > 0 && !slices.Contains(d.IncludeSchemas, schema) {
			if schema != prev {
				d.Resolved.ExcludedSchemas = append(d.Resolved.ExcludedSchemas, schema)
				prev = schema
			}
			continue
		}
		if name == "" {
			continue
		}
		matches := func(re *regexp.Regexp) bool { return re.MatchString(name) }
		switch {
		case slices.ContainsFunc(exclude[schema], matches):
			d.Resolved.ExcludedTables = append(d.Resolved.ExcludedTables, schema+"."+name)
		case slices.ContainsFunc(skip[schema], matches):
			d.Resolved.TablesWithoutData = append(d.Resolved.TablesWithoutData, schema+"."+name)
		}
	}
	return d, failed
}
