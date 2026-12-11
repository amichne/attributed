#!/usr/bin/env bash
# Collect the notices from the actual Go modules linked into the viewer.
set -euo pipefail
go list -deps -f '{{if and .Module (not .Module.Main)}}{{.Module.Path}} {{.Module.Version}} {{.Module.Dir}}{{end}}' ./cmd/git-attributed-ledger |
  LC_ALL=C sort -u |
  while read -r module version dir; do
    printf '%s %s\n\n' "$module" "$version"
    cat "$dir"/LICENSE*
    printf '\n\n'
  done > cmd/git-attributed-ledger/THIRD_PARTY_LICENSES
