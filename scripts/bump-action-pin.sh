#!/usr/bin/env bash
# Moves this repository's attribution workflow to a newer action release.
# The release workflow runs it after it publishes a release: release-please
# cannot bump the pin in the release pull request, whose own merge runs the
# workflow before the release exists.
#
# Usage: scripts/bump-action-pin.sh TAG [WORKFLOW]
# Prints "bumped OLD TAG" after a change, or "kept OLD" when the pin is
# already at TAG or newer.
set -euo pipefail

tag="${1:?usage: bump-action-pin.sh TAG [WORKFLOW]}"
workflow="${2:-.github/workflows/attribution.yml}"
pattern='uses: amichne/attributed@v[0-9]+\.[0-9]+\.[0-9]+$'

if ! [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "bump-action-pin: $tag is not a release tag such as v0.4.1" >&2
  exit 2
fi
pins="$(grep -cE "$pattern" "$workflow" || true)"
if [ "$pins" != 1 ]; then
  echo "bump-action-pin: want one amichne/attributed pin in $workflow, found $pins" >&2
  exit 1
fi
current="$(grep -oE "$pattern" "$workflow")"
current="${current##*@}"
# A dispatch that republishes an older release must not move the pin back.
if [ "$(printf '%s\n%s\n' "${current#v}" "${tag#v}" | sort -V | tail -n 1)" = "${current#v}" ]; then
  echo "kept $current"
  exit 0
fi
updated="$(mktemp)"
trap 'rm -f "$updated"' EXIT
sed -E "s|(uses: amichne/attributed@)v[0-9]+\.[0-9]+\.[0-9]+$|\1$tag|" "$workflow" >"$updated"
cat "$updated" >"$workflow"
echo "bumped $current $tag"
