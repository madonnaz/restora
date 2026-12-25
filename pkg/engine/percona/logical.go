package percona

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"strings"
)

// StartLogical imports a single schema in a fresh server. Unlike physical
// recovery it needs grants enabled: the dump never runs as the admin.
func StartLogical(ctx context.Context, input io.Reader, compression string, stage *string) (*Sandbox, error) {
	*stage = "OpeningDump"
	if compression == "gzip" {
		reader, err := gzip.NewReader(input)
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		input = reader
	} else if compression != "" {
		return nil, errInvalid
	}
	*stage = "InitializingDatabase"
	dir, err := os.MkdirTemp("/var/lib/mysql", "logical-")
	if err != nil {
		return nil, err
	}
	init := command(ctx, dir, "mysqld", "--no-defaults", "--initialize-insecure", "--basedir=/usr", "--lc-messages-dir=/usr/share/mysql", "--character-sets-dir=/usr/share/mysql/charsets", "--datadir="+dir, "--innodb-use-native-aio=OFF", "--innodb-flush-method=fsync")
	if err := init.Run(); err != nil {
		return nil, err
	}
	*stage = "StartingSandbox"
	box, err := startServer(ctx, dir, true)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			box.Close()
		}
	}()
	run := func(user string, sql io.Reader, args ...string) error {
		cmd := command(ctx, dir, "mysql", "--no-defaults", "--protocol=socket", "--socket="+socket, "--user="+user, "--batch", "--binary-mode", "--local-infile=0", "--skip-reconnect")
		cmd.Args = append(cmd.Args, args...)
		cmd.Stdin = sql
		return cmd.Run()
	}
	*stage = "CreatingSchema"
	if err = run("root", strings.NewReader("CREATE DATABASE restora; CREATE USER 'loader'@'localhost'; GRANT ALL PRIVILEGES ON restora.* TO 'loader'@'localhost';")); err != nil {
		return nil, err
	}
	*stage = "ImportingSQL"
	if err = run("loader", input, "--database=restora"); err != nil {
		return nil, err
	}
	// A complete import must consume the entire stream, including gzip trailers.
	if n, err := io.Copy(io.Discard, input); err != nil || n != 0 {
		return nil, errInvalid
	}
	if err = run("root", strings.NewReader("CREATE USER 'checker'@'localhost'; GRANT SELECT ON restora.* TO 'checker'@'localhost'; SET GLOBAL super_read_only=ON;")); err != nil {
		return nil, err
	}
	box.checkUser = "checker"
	result, err := box.Check(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='restora' AND table_type='BASE TABLE'")
	if err != nil || result.Integer == nil || *result.Integer < 1 {
		return nil, errors.New("no restored tables")
	}
	ok = true
	return box, nil
}
