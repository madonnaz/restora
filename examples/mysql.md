# Verify MySQL logical backups

This experimental feature requires Restora v0.2.0 or later. For Kubernetes, update the CRDs, operator and matching Percona runner. It verifies an existing single-database dump on Percona Server for MySQL 8.0.36. The SQL can be plain or gzip compressed. For physical XtraBackup copies use [the physical recovery guide](percona.md).

Use a dump made for one database, for example with `mysqldump --set-gtid-purged=OFF --no-tablespaces shop`. Avoid `--databases`, global settings, account creation, cross-database references and objects requiring privileged definers. Restora imports into an empty schema called `restora` with a restricted loader over a local socket. At least one base table must exist. After import the server switches to read-only mode. Checks run as a separate user with SELECT on restora.* and local file loading disabled. Each check must return one integer.

## Standalone

Build with `make build percona-image`. Configure AWS credentials with read access to the objects. Save these checks as `mysql-checks.yaml`.

```yaml
- name: orders
  sql:
    query: SELECT COUNT(*) FROM restora.orders
    expect: {gt: 0}
```

```sh
bin/restora doctor --region eu-central-1 --from s3://example-bucket/shop/logical/ \
  --match '*.sql.gz' --min-age 15m --format mysqldump --compression gzip \
  --runner-image restora-percona:dev

bin/restora verify --region eu-central-1 --from s3://example-bucket/shop/logical/orders.sql.gz \
  --format mysqldump --compression gzip --runner-image restora-percona:dev \
  --checks mysql-checks.yaml --output json > receipt.json
bin/restora report --input receipt.json > report.html
```

For plain SQL omit `--compression gzip`. Supply a trusted `--sha256` for the stored object when available. Scope remains unknown because a logical dump can omit tables and rows.

## Kubernetes

Enable `runners.percona` with the matching image and adjust [the policy](existing-mysql.yaml) and [read-only storage](storage-readonly.yaml). The example runs daily at 06:00 UTC. Set scratch capacity for both the downloaded file and the expanded database. Use isolated workers with resource limits. Verification executes untrusted SQL. Automated MySQL backup creation and permanent MySQL restore are outside this workflow.
