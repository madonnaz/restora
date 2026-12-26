# Sourced by the standalone test with its private PostgreSQL and HTTPS MinIO.
# Do not use any host database connection or credentials.
set -euo pipefail
: "${work:?run make test-failures}"
lab=examples/failure-lab
out=$(mktemp -d "$work/failures.XXXXXXXX")
if [[ -n ${RESTORA_LAB_PARENT:-} ]]; then
  out=$(mktemp -d "$RESTORA_LAB_PARENT/failures.XXXXXXXX")
  echo "Synthetic evidence: $out"
fi
fixture_sql() {
  docker exec -i "$pg" psql -X -v ON_ERROR_STOP=1 -At -U postgres -d fixture "$@"
}
docker exec "$pg" createdb -U postgres fixture
fixture_sql < "$lab/fixtures.sql"
{
  "$work/restora" version
  fixture_sql -c 'SHOW server_version'
  docker exec "$pg" pg_dump --version
  docker image inspect --format '{{.Id}}' "$runner" "$minio" "postgres:$major-bookworm"
} > "$out/versions.txt"
printf 'case\tmode\texpected\tactual\tresult\n' > "$out/results.tsv"
capture() {
  local scenario=$1 mode=$2 expected=$3 result=$4 code=0
  shift 4
  local base="$out/$scenario-$mode" key="$scenario"
  if [[ $mode == checks ]]; then set -- --checks "$lab/checks.yaml" "$@"; fi
  if [[ $scenario == denied || $scenario == checksum ]]; then key=good; fi
  cli verify --from "s3://backups/lab/$key.dump" --postgres-version 17 --runner-image "$runner" \
    --output json "$@" > "$base.stdout" 2>"$work/diagnostic" || code=$?
  # Keep just the bounded error record, never SDK diagnostics or environment.
  if [[ $code != 0 ]]; then
    tail -1 "$work/diagnostic" | jq -ce '{code,reason}' > "$base.stderr"
  else
    : > "$base.stderr"
  fi
  if [[ $code != "$expected" ]]; then
    echo "$scenario ($mode) expected $expected, got $code" >&2
    exit 1
  fi
  case "$result" in
    NoMatchingArtifact|StorageAccessDenied|ChecksumMismatch)
      [[ ! -s "$base.stdout" ]]
      jq -e --arg r "$result" --argjson c "$code" '.reason==$r and .code==$c' "$base.stderr" >/dev/null
      printf '%s\t%s\t%s\t%s\t%s\n' "$scenario" "$mode" "$expected" "$code" "$result" | tee -a "$out/results.tsv"
      return ;;
    damaged)
      jq -se 'length==1 and .[0].success==false and .[0].stage=="Restoring" and .[0].reason=="RestoreFailed"' "$base.stdout" >/dev/null ;;
    *)
      jq -se --arg failures "$result" --arg mode "$mode" '
        length==1 and (.[0] | .stage=="Checking" and .success==($failures=="pass")
        and .summary.total==(if $mode=="checks" then 4 else 0 end)
        and .summary.skipped==0 and .summary.warnings==0
        and ([.details.results[]? | select(.status=="Failed") | .name] | sort | join(","))==
          (if $failures=="pass" then "" else $failures end))' "$base.stdout" >/dev/null ;;
  esac
  "$work/restora" report --input "$base.stdout" > "$base.html"
  if [[ $mode == default && $code == 0 ]]; then
    grep -q 'Restore only' "$base.html"
    result=restore-only
  fi
  printf '%s\t%s\t%s\t%s\t%s\n' "$scenario" "$mode" "$expected" "$code" "$result" | tee -a "$out/results.tsv"
}
fixture() {
  local scenario=$1 expected=$2 result=$3
  docker exec "$pg" pg_dump -U postgres --no-owner --no-acl -Fc fixture > "$work/$scenario.dump"
  # Independently restore the same archive with stock tools and query its rows.
  docker exec "$pg" createdb -U postgres reference
  docker exec -i "$pg" pg_restore -U postgres --exit-on-error --no-owner --no-acl -d reference < "$work/$scenario.dump"
  docker exec "$pg" psql -X -v ON_ERROR_STOP=1 -At -U postgres -d reference -c \
    "SELECT count(*),sum(amount),(SELECT marker FROM identity_marker),max(created_at)>=now()-interval '24 hours' FROM orders" > "$out/$scenario.sql-result"
  docker exec "$pg" dropdb -U postgres reference
  grep -Fxq "$expected" "$out/$scenario.sql-result"
  mc pipe "local/backups/lab/$scenario.dump" < "$work/$scenario.dump"
  capture "$scenario" default 0 pass
  if [[ $result == pass ]]; then capture "$scenario" checks 0 pass
  else capture "$scenario" checks 3 "$result"; fi
}
fixture good '100|50500|42|t' pass
fixture_sql -c 'DELETE FROM orders WHERE id=100'
fixture missing-row '99|49500|42|t' order-count,order-total
fixture_sql -c "INSERT INTO orders VALUES (100,1000,now()); UPDATE identity_marker SET marker=41"
fixture wrong-database '100|50500|41|t' database-identity
fixture_sql -c "UPDATE identity_marker SET marker=42; UPDATE orders SET created_at=now()-interval '3 days'"
fixture stale '100|50500|42|f' latest-order
head -c 100 "$work/good.dump" > "$work/truncated.dump"
mc pipe local/backups/lab/truncated.dump < "$work/truncated.dump"
for mode in default checks; do
  capture truncated "$mode" 1 damaged
  capture missing "$mode" 6 NoMatchingArtifact
  AWS_ACCESS_KEY_ID=invalidtestkey capture denied "$mode" 1 StorageAccessDenied
  capture checksum "$mode" 1 ChecksumMismatch --sha256 "$(printf '%064d' 0)"
done
(cd "$work" && shasum -a 256 good.dump missing-row.dump wrong-database.dump stale.dump truncated.dump) > "$out/SHA256SUMS"
echo 'PostgreSQL 17 failure lab passed.'
