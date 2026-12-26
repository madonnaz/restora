# Getting help

Start with the [local test](README.md#try-it-locally), [configuration examples](examples/README.md) or [monitoring guide](charts/restora/MONITORING.md).

## When a verification fails

1. Inspect the latest attempt and the path of the last verified copy separately. Check the age of each object. An older success says nothing about a newer upload.
2. Check the storage prefix, read permissions, minimum age and checksum sidecar. Confirm the backup format and database major version with the producer.
3. Inspect the failed Job for scheduling, scratch capacity and timeout errors. If restore succeeded, review the named SQL or table check. Reproduce in a disposable environment before attempting permanent recovery.

For help, [search existing issues](https://github.com/madonnaz/restora/issues) or [open an issue](https://github.com/madonnaz/restora/issues/new/choose). Include the version, a minimal synthetic example and sanitized errors. Community support is best effort. Never attach backups, credentials, raw status dumps or production logs. Follow the [security policy](SECURITY.md) for sensitive reports.

## Recovery stopped with CleanupPending or OutcomeUnknown

Stop automatic retries. Record the operation UID and inspect the target with a database administrator. With CleanupPending the restore may already have succeeded but removal of its guard failed. With OutcomeUnknown the write result is uncertain. Check the expected schema, data and guard ownership before accepting the target. Do not remove a guard blindly or restore over existing data. If a new attempt is needed, use a separate empty database.

## Manual verification

A verification by backup name inherits the policy checks. Additional checks need distinct names. A conflicting definition fails with PolicyCheckConflict. After upgrading from a development build, rerun verification on the copies you intend to use before relying on old results or enabling deletion.


## Interpreting standalone verification

The CLI table shows data checks separately from the restore outcome. `none` means zero checks ran. `unknown` means the summary is missing. A historical successful operation without a summary in Kubernetes or a portable report is shown as `Unknown` with `MissingCheckSummary`. Retest it before relying on it. A malformed runner receipt is rejected.

For JSON automation check the process exit code and require a complete result. Missing objects or selection misses return 6 (`NoMatchingArtifact`). Storage permission errors return 1 (`StorageAccessDenied`). A trusted checksum mismatch returns 1 (`ChecksumMismatch`). These failures can occur before a receipt is produced. Check stderr and the object version, permissions or digest before retrying. A denied request cannot establish whether the key exists. See the [failure lab](examples/failure-lab/README.md).
