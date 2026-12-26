# PostgreSQL 17 failure lab

Can a dump restore cleanly while losing an order or pointing at the wrong database? Reproduce both outcomes on synthetic data from the repository root.

```sh
make test-failures
```

Use a disposable Docker host with the [local test prerequisites](../../README.md#try-it-locally), jq, shasum, Helm and kubectl. The first run downloads images and kind. The test creates a private PostgreSQL server and HTTPS MinIO instance, then a temporary kind cluster with its own kubeconfig. It uses generated test credentials and removes the containers and cluster on exit. Never substitute production credentials or data. The test mutates its own backups and exercises retention.

For the standalone portion only, run `make e2e-standalone PG=17`. The [standalone test](../../test/standalone/run.sh) supplies the environment to [run.sh](run.sh). The [kind test](../../test/kind/run.sh) exercises the operator. Both run in the existing CI matrix.

## What to expect

The [fixture](fixtures.sql) contains 100 orders totalling 50,500 and a database marker of 42. Each intact custom archive is independently restored with stock pg_restore into an empty reference database. SQL checks the row count, sum, marker and latest timestamp. Restora then tests the exact same bytes twice, first without rules and then with [four explicit checks](checks.yaml).

| Input | Default exit | With checks | Evidence |
| --- | --- | --- | --- |
| Correct archive | 0 | 0 | 100 rows, sum 50,500 and marker 42 |
| Missing order 100 | 0 | 3 | 99 rows and sum 49,500 |
| Wrong database | 0 | 3 | Marker 41 |
| Fresh upload with old rows | 0 | 3 | Newest order is three days old, limit is 24 hours |
| First 100 bytes of an archive | 1 | 1 | RestoreFailed |
| Missing key | 6 | 6 | NoMatchingArtifact |
| Access denied | 1 | 1 | StorageAccessDenied |
| Wrong expected SHA-256 | 1 | 1 | ChecksumMismatch |

A zero exit without checks records a successful test restore only. Row counts and sums cannot detect every possible change. Object modification time measures upload age. The latest row time measures application activity, not the snapshot timestamp.

The cluster tests cover two additional selection cases on a separate managed policy with partial scope.

- **A passes, then A fails.** After a one-byte mutation, a checksum failure revokes the only remaining copy. The restore preview exits 1 with `NoVerifiedBackup`.
- **A passes, B fails.** A stricter manual check on B fails while policy rules remain unchanged. The gate exits 1 with `LatestAttemptFailed`. The preview exits 0 and selects A. A new successful check on B restores readiness. Changing the required policy rules then invalidates both prior passes.

## Inspect the evidence

`make test-failures` prints a unique directory under `bin/failure-lab/`. It contains expected and actual exit codes in `results.tsv`, tool versions and image IDs, independent SQL results, SHA-256 hashes, JSON stdout, sanitized error records and HTML reports where available. Hashes identify archives from one run. Timestamps and archive metadata change between runs. The cluster prints the two selection outcomes to the terminal. Check the final Make exit status before accepting any partial run.

For a real automated check, capture the exit code first. The example below expects these four checks and a trusted runner. Adapt paths, bucket and region before use.

```bash
set -euo pipefail
bin/restora verify --from s3://example/orders.dump --region us-east-1 \
  --postgres-version 17 --runner-image restora-runner:17-dev \
  --checks examples/failure-lab/checks.yaml --output json > receipt.json
jq -se 'length == 1 and (.[0] | .operation == "verify" and .success == true
  and .summary.total == 4 and .summary.passed == 4)' receipt.json
```

On an early fetch or checksum error there is no completed restore receipt. JSON mode leaves stdout empty and emits a bounded code and reason on stderr. SDK warnings can precede that diagnostic. Never treat an empty stream or a successful report export as a passed verification. Keep real outputs private.
