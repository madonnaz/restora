# Verify physical Percona Server backups

This experimental path targets Percona Server for MySQL 8.0.36-28 with XtraBackup 8.0.35-36. It verifies existing full compressed backups only. Incremental, partial, encrypted and logical dumps, backup creation, and permanent MySQL restores are outside this workflow. The integration fixture uses Zstandard. The reader also recognizes LZ4 payloads.

For single-database SQL files, use [MySQL logical verification](mysql.md).

## Choose a source

- Use `xbstream` for one complete XtraBackup stream with internally compressed files. Confirm the producer used `--stream=xbstream --compress`. A filename such as `20261221_000004-full_backup` alone does not identify the format.
- Use `xbcloud` for a completed `xbcloud put --md5` upload. Point to the final inventory, e.g. `shop/run.md5`, with parts under `shop/run/`. Restora reads the inventory and parts via the S3 SDK. It requires a contiguous sequence per file, checks each part against its inventory entry and compares listings before and after the read. A prefix without the final inventory is unsupported. The inventory is limited to 64 MiB and 500,000 entries.

Grant list and read access only to the backup prefix. A trusted `--sha256` pins the selected object (the stream or the inventory). MD5 is used for compatibility with the producer's part checks. It does not authenticate the publisher. Use immutable, unique keys. A computed artifact ID identifies the downloaded object even when no expected SHA-256 is available.

## Run locally

Build the CLI and the dedicated image with `make build percona-image`. To use a published image instead, replace `restora-percona:dev` with `ghcr.io/madonnaz/restora-runner-percona:8.0.36-sha-<full-commit>` from a successful workflow run. Save the following list as `checks.yaml`. Each check must be a single SELECT returning one integer. Boolean expectations accept 0 or 1. Qualify table names with the database name.

```yaml
- name: orders
  sql:
    query: SELECT COUNT(*) FROM shop.orders
    expect: {gt: 0}
```

```sh
bin/restora verify --region eu-central-1 --runner-image restora-percona:dev \
  --from s3://example-bucket/shop/20261221_000004-full_backup --format xbstream \
  --checks checks.yaml --timeout 2h --output json

bin/restora verify --region eu-central-1 --runner-image restora-percona:dev \
  --from s3://example-bucket/shop/run.md5 --format xbcloud \
  --checks checks.yaml --timeout 2h --output json
```

The host downloads the archive into its temporary directory. Docker mounts the file read-only and uses a disposable disk volume for the data directory. Keep enough free space for both the stream and the expanded database, plus redo and temporary files. Use an isolated worker with storage quotas. The Linux runner checks for a 256 MiB filesystem reserve, which cannot enforce a per-job quota.

## Kubernetes

Install the updated CRDs and operator. Set the Helm value `runners.percona` to the matching GHCR image or load your locally built image onto each test node and set the value to `restora-percona:dev`. It defaults to empty. Apply [read-only storage](storage-readonly.yaml) and [the example policy](existing-percona.yaml) after changing the prefix, schedule, SQL and scratch capacity. For xbcloud change the format to `xbcloud` and the match pattern to `"*.md5"`. A single Verification can use the same format, percona version, storageRef and exact path under `spec.artifact`.

The fetch container gets S3 credentials. The sandbox has a separate environment and a socket filter. It extracts the stream, checks backup metadata, runs prepare, starts a temporary server with networking and grant checks disabled, then checks connectivity and executes the configured SQL. This does not test production credentials or grants. Treat backups as untrusted and run in a disposable environment. Results for external copies stay in Kubernetes or CLI output.

## Integration tests

Run `make e2e-percona` for a synthetic database, a TLS MinIO bucket, both formats and negative checks. Then run `RESTORA_TEST_PERCONA=1 make e2e-kind` for the Kubernetes policy test.
