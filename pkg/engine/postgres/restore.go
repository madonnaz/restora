package postgres

import (
	"bufio"
	"context"
	"io"
	"os"
	"strings"

	"github.com/madonnaz/restora/pkg/engine"
)

const guard = "restora_restore_guard"
const checkEmpty = `SELECT NOT EXISTS (
 SELECT FROM pg_namespace WHERE nspname NOT IN ('information_schema','public') AND nspname !~ '^pg_'
 UNION ALL SELECT FROM pg_depend WHERE refclassid='pg_namespace'::regclass
   AND refobjid='public'::regnamespace
 UNION ALL SELECT FROM pg_foreign_server
 UNION ALL SELECT FROM pg_foreign_data_wrapper
 UNION ALL SELECT FROM pg_language WHERE lanname NOT IN ('internal','c','sql','plpgsql')
 UNION ALL SELECT FROM pg_extension WHERE extname <> 'plpgsql'
 UNION ALL SELECT FROM pg_largeobject_metadata
 UNION ALL SELECT FROM pg_event_trigger
 UNION ALL SELECT FROM pg_publication
)`

// Serialize competing Restora operations per database and recheck emptiness
// after acquiring the lock. A stale preflight must not permit a second write.
func claimSQL(uid string) string {
	return "BEGIN ISOLATION LEVEL READ COMMITTED; SET LOCAL search_path=pg_catalog; SELECT pg_advisory_xact_lock(180512291, 1); SELECT 1 / ((" + checkEmpty + "))::int; CREATE SCHEMA " + guard + "; CREATE TABLE " + guard + ".operation(uid text PRIMARY KEY); INSERT INTO " + guard + ".operation VALUES (" + literal(uid) + "); COMMIT"
}

func literal(s string) string {
	return "E'" + strings.NewReplacer("'", "''", "\\", "\\\\").Replace(s) + "'"
}

func (c Config) restoreCustom(ctx context.Context, env []string, src io.Reader) error {
	if c.RestoreProgress != nil {
		src = io.TeeReader(src, c.RestoreProgress)
	}
	args := []string{"-w", "--single-transaction", "--exit-on-error", "--no-owner", "--no-privileges", "--dbname=" + envDB(env)}
	return run(c.command(ctx, env, "pg_restore", args...), src, nil, "RestoreFailed")
}
func envDB(env []string) string {
	for _, s := range env {
		if strings.HasPrefix(s, "PGDATABASE=") {
			return strings.TrimPrefix(s, "PGDATABASE=")
		}
	}
	return ""
}

func (c Config) inspectArchive(ctx context.Context, f *os.File) error {
	// Inspect precisely the bytes that will be restored after the rewind.
	if offset, err := f.Seek(0, io.SeekCurrent); err != nil || offset != 0 {
		return failure("ArchiveInvalid")
	}
	cmd := c.command(ctx, nil, "pg_restore", "--list")
	cmd.Stdin = f
	out, err := cmd.StdoutPipe()
	if err != nil {
		return failure("ArchiveInvalid")
	}
	if err = cmd.Start(); err != nil {
		return failure("ArchiveInvalid")
	}
	bad := false
	scanner := bufio.NewScanner(out)
	for scanner.Scan() {
		if strings.Contains(strings.ToLower(scanner.Text()), guard) {
			bad = true
		}
	}
	out.Close()
	if cmd.Wait() != nil || scanner.Err() != nil {
		return failure("ArchiveInvalid")
	}
	if bad {
		return failure("ReservedSchema")
	}
	_, err = f.Seek(0, 0)
	if err != nil {
		return failure("ArchiveInvalid")
	}
	return nil
}

// Restore is for trusted, checksum-verified archives only. A durable marker
// survives a lost connection or runner crash and prevents replay.
func (c Config) Restore(ctx context.Context, src io.Reader, format engine.Format) error {
	if format != engine.PostgresCustom || c.OperationUID == "" || src == nil || c.Major == "" {
		return invalid
	}
	conn, err := c.connection()
	if err != nil {
		return err
	}
	if c.SourceURL != "" {
		source, err := (Config{URL: c.SourceURL}).connection()
		if err != nil {
			return err
		}
		if source.host == conn.host && source.port == conn.port && source.database == conn.database {
			return failure("SourceEqualsTarget")
		}
	}
	if err = c.checkBinary(ctx, "pg_restore", c.Major); err != nil {
		return err
	}
	f, ok := src.(*os.File)
	if !ok {
		f, err = os.CreateTemp(c.Scratch, "restore-*.dump")
		if err != nil {
			return failure("ScratchUnavailable")
		}
		defer os.Remove(f.Name())
		defer f.Close()
		if _, err = io.Copy(f, src); err != nil {
			return failure("ArchiveReadFailed")
		}
		if _, err = f.Seek(0, 0); err != nil {
			return failure("ArchiveReadFailed")
		}
	}
	if err = c.inspectArchive(ctx, f); err != nil {
		return err
	}
	if _, err = c.Discover(ctx); err != nil {
		return err
	}
	empty, err := c.query(ctx, conn.env, "SET search_path=pg_catalog; "+checkEmpty)
	if err != nil {
		return err
	}
	if empty != "t" {
		return ErrTargetNotEmpty
	}
	uid := literal(c.OperationUID)
	if _, err = c.query(ctx, conn.env, claimSQL(c.OperationUID)); err != nil {
		return failure("RestoreGuardFailed")
	}
	if err = c.restoreCustom(ctx, conn.env, f); err != nil {
		return ErrOutcomeUnknown
	}
	// RESTRICT prevents cleanup of unrelated objects. A failed assertion rolls
	// the transaction back before either DROP can take effect.
	sql := "BEGIN; SET LOCAL search_path=pg_catalog; LOCK TABLE " + guard + ".operation IN ACCESS EXCLUSIVE MODE; SELECT 1 / ((count(*)=1 AND bool_and(uid=" + uid + "))::int) FROM " + guard + ".operation; DROP TABLE " + guard + ".operation; DROP SCHEMA " + guard + " RESTRICT; COMMIT"
	if _, err = c.query(ctx, conn.env, sql); err != nil {
		return failure("CleanupPending")
	}
	return nil
}
