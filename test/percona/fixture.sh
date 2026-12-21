set -eu
cd /var/lib/mysql
mysqld --no-defaults --initialize-insecure --datadir=$PWD
mysqld --no-defaults --skip-networking --mysqlx=OFF --socket=/tmp/source.sock --pid-file=/tmp/source.pid --datadir=$PWD &
pid=$!
for i in {1..60};do mysql --no-defaults -uroot -S/tmp/source.sock -e 'CREATE DATABASE shop; CREATE TABLE shop.orders(id int); INSERT INTO shop.orders VALUES(1),(2)' >/dev/null && break; if [[ "$i" == 60 ]];then exit 1;fi; sleep 1; done
xtrabackup --no-defaults --backup --user=root --socket=/tmp/source.sock --datadir=$PWD --target-dir=/tmp/b --stream=xbstream --compress=zstd
kill $pid
wait $pid
