# Working on Restora

For usage questions start with [the agent quick reference](site/public/agents.md) and [documentation index](site/public/llms.txt). Check the user's installed version against the changelog. Examples on main may require a newer release.

## Code map

- CLI routing starts in `cmd/restora`. Kubernetes commands live in `internal/clustercli` and Docker commands in `internal/standalone`.
- Edit API types and admission rules in `api/v1alpha1`. Run `make generate` to refresh deep copies, committed CRDs and local Helm CRD copies.
- Policy decisions live in `internal/controller`, `internal/readiness` and `internal/retention`. Keep the latest attempt, successful backup and verified copy distinct.
- Storage selection lives in `pkg/storage/s3`. Engines, data checks and report rendering live in `pkg/engine`, `pkg/checks` and `internal/htmlreport`.
- See [contribution guidance](CONTRIBUTING.md) and [security boundaries](SECURITY.md). Use synthetic data for examples and tests. Preserve read-only external backup access, sandbox isolation and retention safeguards.

## Validation

Run targeted Go tests while editing, then `make check` and `go test -race ./...` for Go changes. Use `make test-monitoring` for alert changes. Docker suites are `make e2e-standalone PG=17`, `make e2e-percona` and `make e2e-kind`. The kind suite creates its own cluster and kubeconfig.

For site changes run `python3 site/check.py` and `node --check site/public/app.js`. Keep [the public index](site/public/llms.txt) in sync with versioned docs and examples.
