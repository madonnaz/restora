#!/usr/bin/env bash
# All backups are generated locally in disposable, isolated containers.
set -euo pipefail
cd "$(dirname "$0")/../.."
work=$(mktemp -d)
s3=restora-xb-$(openssl rand -hex 6)
image=${RESTORA_TEST_PERCONA_IMAGE:-restora-percona:dev}
cleanup() {
  docker rm -fv "$s3" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
go build -o "$work/restora" ./cmd/restora
docker run --rm -i --network none --entrypoint bash "$image" < test/percona/fixture.sh > "$work/full"
mkdir "$work/certs"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=localhost \
  -addext subjectAltName=IP:127.0.0.1 -keyout "$work/certs/private.key" \
  -out "$work/certs/public.crt" 2>/dev/null
chmod 644 "$work/certs/private.key"
export AWS_ACCESS_KEY_ID=testuser AWS_SECRET_ACCESS_KEY="$(openssl rand -hex 16)"
export AWS_SHARED_CREDENTIALS_FILE=/dev/null AWS_CONFIG_FILE=/dev/null
unset AWS_SESSION_TOKEN AWS_PROFILE AWS_ENDPOINT_URL AWS_ENDPOINT_URL_S3
export MINIO_ROOT_USER=$AWS_ACCESS_KEY_ID MINIO_ROOT_PASSWORD=$AWS_SECRET_ACCESS_KEY
docker run -d --name "$s3" -p 127.0.0.1::9000 -v "$work/certs:/certs:ro" \
  -e MINIO_ROOT_USER -e MINIO_ROOT_PASSWORD --entrypoint minio bitnamilegacy/minio:latest server /tmp/db --certs-dir /certs >/dev/null
endpoint="https://$(docker port "$s3" 9000/tcp)"
for i in {1..60};do
  if curl --cacert "$work/certs/public.crt" -fs "$endpoint/minio/health/ready" >/dev/null;then break;fi
  sleep 1
done
mc() {
  docker exec -i "$s3" sh -c 'export MC_HOST_local="https://$MINIO_ROOT_USER:$MINIO_ROOT_PASSWORD@127.0.0.1:9000"; exec mc --insecure "$@"' sh "$@"
}
mc mb local/backups
mc pipe local/backups/sample-full_backup < "$work/full"
docker run --rm -i --network "container:$s3" -e MINIO_ROOT_USER -e MINIO_ROOT_PASSWORD --entrypoint sh \
  percona/percona-xtrabackup:8.0@sha256:368c3429c4ccddc46eb88e7f6afb0dd31db28e5611a053f4bb6401e4251a3319 \
  -c 'xbcloud put --storage=s3 --s3-endpoint=https://127.0.0.1:9000 --insecure --s3-bucket=backups --s3-bucket-lookup=path --s3-access-key="$MINIO_ROOT_USER" --s3-secret-key="$MINIO_ROOT_PASSWORD" --md5 test/full' < "$work/full"
echo '- name: orders
  sql: {query: "SELECT COUNT(*) FROM shop.orders", expect: {eq: 2}}' > "$work/checks.yaml"
verify(){
  "$work/restora" verify --region us-east-1 --ca "$work/certs/public.crt" --force-path-style --endpoint "$endpoint" \
    --from "s3://backups/$1" --format "$2" --runner-image "$image" --checks "$work/checks.yaml" --output json
}
verify sample-full_backup xbstream
verify test/full.md5 xbcloud
sed 's/eq: 2/eq: 3/' "$work/checks.yaml" > "$work/wrong.yaml"
mv "$work/wrong.yaml" "$work/checks.yaml"
if verify sample-full_backup xbstream; then exit 1; else test "$?" -eq 3; fi
sed 's/eq: 3/eq: 2/' "$work/checks.yaml" > "$work/right.yaml"
mv "$work/right.yaml" "$work/checks.yaml"
mc rm local/backups/test/full/shop/orders.ibd.zst.00000000000000000000
if verify test/full.md5 xbcloud; then exit 1; fi
head -c 1024 "$work/full" | mc pipe local/backups/broken
if verify broken xbstream; then exit 1; fi
# Logical single-schema dumps use an unprivileged loader in the same offline runner.
sed 's/shop.orders/restora.orders/' "$work/checks.yaml" > "$work/logical.yaml"
cat >>"$work/logical.yaml" <<'YAML'
- name: check-user
  sql: {query: "SELECT CURRENT_USER()='checker@localhost'", expect: {eq: 1}}
YAML
logical(){
  local path=$1
  shift
  "$work/restora" verify --region us-east-1 --ca "$work/certs/public.crt" --force-path-style --endpoint "$endpoint" \
    --from "s3://backups/$path" --format mysqldump --runner-image "$image" --checks "$work/logical.yaml" --output json "$@"
}
docker run --rm -i --network none --user mysql --entrypoint bash \
  percona/percona-server:8.0.36-28.1-multi@sha256:b1b7a982ebcaaea8abd669e9970f4072c12aeb43bf568d2156409bc7604bddef \
  < test/percona/logical.sh >"$work/dump.sql"
mc pipe local/backups/orders.sql < "$work/dump.sql"
gzip -c "$work/dump.sql" | mc pipe local/backups/orders.sql.gz
logical orders.sql
logical orders.sql.gz --compression gzip
gzip -c "$work/dump.sql" >"$work/bad.gz"
printf 'broken' >>"$work/bad.gz"
mc pipe local/backups/bad.gz < "$work/bad.gz"
if logical bad.gz --compression gzip; then exit 1; fi
echo 'CREATE TABLE orders(id INT); INSERT INTO orders VALUES(1);' | mc pipe local/backups/short.sql
if logical short.sql; then exit 1; else test "$?" -eq 3; fi
echo 'CREATE DATABASE other;' | mc pipe local/backups/invalid.sql
if logical invalid.sql; then exit 1; fi
echo 'Percona integration passed.'
