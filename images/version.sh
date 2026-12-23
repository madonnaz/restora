#!/usr/bin/env bash
set -euo pipefail
[[ "$GITHUB_SHA" =~ ^[0-9a-f]{40}$ ]] || exit 1
number='(0|[1-9][0-9]*)'
if [[ "$GITHUB_REF" =~ ^refs/tags/v($number\.$number\.$number)$ ]]; then
  echo "${BASH_REMATCH[1]}"
elif [[ "$GITHUB_REF" == refs/tags/* ]]; then
  echo "Expected a stable vMAJOR.MINOR.PATCH tag" >&2
  exit 1
else
  echo "sha-$GITHUB_SHA"
fi
