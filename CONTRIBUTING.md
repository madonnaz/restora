# Contributing to Restora

Describe the problem and expected recovery behavior. Use synthetic data for tests and examples. See the [security policy](SECURITY.md) for private reports.

1. Make a focused change and add a regression test. Keep credentials, kubeconfigs and database dumps outside the repository.
2. Edit API types in `api/v1alpha1`. Run `make generate` and include the generated Go files and CRDs under `config/crd/bases`. The chart's CRD copies are generated locally.
3. Run `make check`, `go test -race ./...` and `git diff --check`. The admission test validates every YAML example under `examples/`.
4. For changes to backup, verification or recovery, run the relevant [end-to-end tests](README.md#try-it-locally). Report the PostgreSQL versions tested and any skipped checks.

Submit only material you have the right to contribute under the [Apache License, Version 2.0](LICENSE).
