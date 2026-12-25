#!/usr/bin/env bash
# Produce a single-database dump with the real client, including its SET and LOCK statements.
set -euo pipefail
cd /var/lib/mysql
mysqld --no-defaults --initialize-insecure --datadir="$PWD"
mysqld --no-defaults --skip-networking --mysqlx=OFF --socket=/tmp/source.sock --pid-file=/tmp/source.pid --datadir="$PWD" &
pid=$!
for i in {1..60}; do
  if mysql --no-defaults -uroot -S/tmp/source.sock -e 'CREATE DATABASE shop; CREATE TABLE shop.orders(id int); INSERT INTO shop.orders VALUES(1),(2)' >/dev/null; then break; fi
  sleep 1
done
mysqldump --no-defaults -uroot -S/tmp/source.sock --set-gtid-purged=OFF --no-tablespaces shop
kill "$pid"
wait "$pid"
