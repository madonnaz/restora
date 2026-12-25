#!/usr/bin/env bash
# Run from a Docker-enabled host. All database clients run inside the
# disposable postgres container. No host PostgreSQL or AWS config is used.
set -euo pipefail
cd "$(dirname "$0")/../.."
work=$(mktemp -d)
name=restora-e2e-$(openssl rand -hex 6)
pg=$name-pg
s3=$name-s3
major=${RESTORA_TEST_PG:-17}
runner=${RESTORA_TEST_RUNNER:-restora-runner:$major}
minio=${RESTORA_TEST_MINIO:-bitnamilegacy/minio:latest}
cleanup() {
  docker rm -fv "$pg" "$s3" >/dev/null 2>&1 || true
  docker network rm "$name" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT
go build -o "$work/restora" ./cmd/restora
docker network create "$name" >/dev/null
mkdir "$work/certs"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=localhost \
  -addext subjectAltName=IP:127.0.0.1 -keyout "$work/certs/private.key" \
  -out "$work/certs/public.crt" 2>/dev/null
chmod 644 "$work/certs/private.key"
export AWS_ACCESS_KEY_ID=testuser AWS_SECRET_ACCESS_KEY="$(openssl rand -hex 16)"
export AWS_SHARED_CREDENTIALS_FILE=/dev/null AWS_CONFIG_FILE=/dev/null
unset AWS_SESSION_TOKEN AWS_PROFILE AWS_ENDPOINT_URL AWS_ENDPOINT_URL_S3
export MINIO_ROOT_USER=$AWS_ACCESS_KEY_ID MINIO_ROOT_PASSWORD=$AWS_SECRET_ACCESS_KEY
export POSTGRES_PASSWORD="$(openssl rand -hex 16)"
docker run -d --name "$pg" --network "$name" -e POSTGRES_PASSWORD \
  -e POSTGRES_DB=source "postgres:$major-bookworm" >/dev/null
docker run -d --name "$s3" --network "$name" -p 127.0.0.1::9000 \
  -v "$work/certs:/certs:ro" -e MINIO_ROOT_USER -e MINIO_ROOT_PASSWORD \
  --entrypoint minio "$minio" server /tmp/db --certs-dir /certs >/dev/null
endpoint="https://$(docker port "$s3" 9000/tcp)"
for i in {1..60};do
  if curl --cacert "$work/certs/public.crt" -fs "$endpoint/minio/health/ready" >/dev/null && \
      docker exec "$pg" pg_isready -h 127.0.0.1 -U postgres >/dev/null;then break;fi
  if [[ "$i" == 60 ]];then echo "test services not ready" >&2;exit 1;fi
  sleep 1
done
mc() {
  docker exec -i "$s3" sh -c 'export MC_HOST_local="https://$MINIO_ROOT_USER:$MINIO_ROOT_PASSWORD@127.0.0.1:9000"; exec mc --insecure "$@"' sh "$@"
}
mc mb local/backups
mc version enable local/backups
docker exec "$pg" psql -U postgres -d source -c 'CREATE TABLE invoices(id int); INSERT INTO invoices SELECT generate_series(1,42)' \
  -c "CREATE TABLE documents(body xml); INSERT INTO documents VALUES ('<invoice>42</invoice>')"
docker exec "$pg" createdb -U postgres recovery
# pg_dump, psql and pg_restore must match the test server's major version.
# The engine intentionally strips unrelated environment variables.
for tool in pg_dump psql pg_restore; do
  cat > "$work/$tool" <<SCRIPT
#!/bin/sh
export HOME="$HOME" DOCKER_CONFIG="${DOCKER_CONFIG:-$HOME/.docker}"
exec docker --context "$(docker context show)" exec -i -e PGHOST -e PGPORT -e PGDATABASE -e PGPASSWORD -e PGUSER -e PGSSLMODE "$pg" "$tool" "\$@"
SCRIPT
  chmod +x "$work/$tool"
done
export PATH="$work:$PATH"
export SOURCE_DB="postgresql://postgres:$POSTGRES_PASSWORD@127.0.0.1:5432/source"
export TARGET_DB="postgresql://postgres:$POSTGRES_PASSWORD@127.0.0.1:5432/recovery"
cli() {
  "$work/restora" "$@" --region us-east-1 --endpoint "$endpoint" --ca "$work/certs/public.crt" --force-path-style
}
expect_error() {
  local expected=$1 reason=$2 actual=0
  shift 2
  cli "$@" 2>"$work/err" || actual=$?
  if [[ "$actual" != "$expected" ]] || ! grep -Fxq "$reason" "$work/err"; then
    cat "$work/err" >&2
    echo "expected code $expected ($reason), got $actual" >&2
    exit 1
  fi
}
prefix=s3://backups/managed/
cli backup --to "$prefix" --source-url-env SOURCE_DB
cli list --from "$prefix" --output json >"$work/list.json"
key=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))[0]["key"])' "$work/list.json")
cli inspect --from "$prefix$key"
expect_error 6 NoMatchingArtifact restore --from "$prefix" --latest-verified --target-url-env TARGET_DB --yes
echo '- {name: invoices, rowCount: {table: public.invoices, min: 42, max: 42}}' >"$work/checks.yaml"
cli verify --from "$prefix$key" --runner-image "$runner" --checks "$work/checks.yaml" --output json >"$work/receipt.json"
"$work/restora" report --input "$work/receipt.json" >"$work/verified.html"
grep -q '>Succeeded<' "$work/verified.html"
grep -q '>invoices<' "$work/verified.html"
"$work/restora" report --format json --input "$work/receipt.json" | "$work/restora" report --input - >"$work/roundtrip.html"
grep -q '>invoices<' "$work/roundtrip.html"
cli restore --plan --from "$prefix" --latest-verified --output json | python3 -c 'import json,sys; p=json.load(sys.stdin); assert p["verified"] and p["checks"]["passed"]==1 and p["readOnly"]'
cli doctor --from "$prefix$key" --runner-image "$runner" --deep
cli restore --from "$prefix" --latest-verified --target-url-env TARGET_DB --yes
[[ "$(docker exec "$pg" psql -U postgres -d recovery -Atc 'SELECT count(*) FROM invoices')" == 42 ]]
[[ "$(docker exec "$pg" psql -U postgres -d recovery -Atc 'SELECT body::text FROM documents')" == '<invoice>42</invoice>' ]]
expect_error 1 TargetNotEmpty restore --from "$prefix" --latest-verified --target-url-env TARGET_DB --yes
# Interrupt the sandbox after the manifest and archive were resolved.
# A stale success must no longer authorize latest-verified recovery.
mkdir "$work/slow"
printf '#!/bin/sh\nif [ "$1" = run ]; then exec sleep 15; fi\nexit 0\n' > "$work/slow/docker"
chmod +x "$work/slow/docker"
PATH="$work/slow:$PATH" expect_error 4 DeadlineExceeded verify --from "$prefix$key" --runner-image "$runner" --checks "$work/checks.yaml" --timeout 3s
expect_error 6 NoMatchingArtifact restore --from "$prefix" --latest-verified --target-url-env TARGET_DB --yes
cli verify --from "$prefix$key" --runner-image "$runner" --checks "$work/checks.yaml"
echo '- {name: invoices, rowCount: {table: public.invoices, min: 43}}' >"$work/invalid.yaml"
expect_error 3 CheckFailed verify --from "$prefix$key" --runner-image "$runner" --checks "$work/invalid.yaml" --output html >"$work/failed.html"
grep -q '>Failed<' "$work/failed.html"
grep -q 'ChecksFailed' "$work/failed.html"
expect_error 6 NoMatchingArtifact restore --from "$prefix" --latest-verified --target-url-env TARGET_DB --yes
docker exec "$pg" pg_dump -U postgres source | gzip | mc pipe local/backups/external.sql.gz
expect_error 6 NoMatchingArtifact doctor --from s3://backups/ --match '*.sql.gz' --min-age 24h --postgres-version "$major" >"$work/skipped.json"
python3 -c 'import json,sys; assert json.load(open(sys.argv[1]))["selection"]["tooYoung"] == 1' "$work/skipped.json"
cli doctor --from s3://backups/ --match '*.sql.gz' --format pg_dump_plain --compression gzip --postgres-version "$major" --runner-image "$runner" --deep --output json |
  python3 -c 'import json,sys; p=json.load(sys.stdin); assert p["selection"]["eligible"]==1 and p["selection"]["unmatched"]>0 and p["uri"].endswith("external.sql.gz")'
cli verify --from s3://backups/external.sql.gz --format pg_dump_plain --compression gzip \
  --postgres-version "$major" --runner-image "$runner" --checks "$work/checks.yaml"
expect_error 1 ChecksumMismatch verify --from s3://backups/external.sql.gz --format pg_dump_plain --compression gzip \
  --postgres-version "$major" --sha256 "$(printf '%064d' 0)" --runner-image "$runner" --output html >"$work/mismatch.html"
grep -q 'ChecksumMismatch' "$work/mismatch.html"
echo 'Standalone integration passed.'
