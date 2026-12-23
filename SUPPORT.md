# Getting help

Start with the [local test](README.md#try-it-locally), [configuration examples](examples/README.md) or [monitoring guide](charts/restora/MONITORING.md).

## When a verification fails

1. Inspect the latest attempt and the path of the last verified copy separately. Check the age of each object. An older success says nothing about a newer upload.
2. Check the storage prefix, read permissions, minimum age and checksum sidecar. Confirm the backup format and database major version with the producer.
3. Inspect the failed Job for scheduling, scratch capacity and timeout errors. If restore succeeded, review the named SQL or table check. Reproduce in a disposable environment before attempting permanent recovery.

For help, [search existing issues](https://github.com/madonnaz/restora/issues) or [open an issue](https://github.com/madonnaz/restora/issues/new/choose). Include the version, a minimal synthetic example and sanitized errors. Community support is best effort. Never attach backups, credentials, raw status dumps or production logs. Follow the [security policy](SECURITY.md) for sensitive reports.
