#!/usr/bin/env bash
# Installs one git-attributed release for the GitHub Action and puts it on
# PATH. The archive must match the release's checksums.txt, and unless
# ATTRIBUTED_VERIFY_ATTESTATION is false, its build provenance attestation
# must verify against amichne/attributed.
#
# Environment: ATTRIBUTED_VERSION (a release tag such as v0.3.0),
# ATTRIBUTED_VERIFY_ATTESTATION, GH_TOKEN, RUNNER_OS, RUNNER_ARCH,
# RUNNER_TEMP, GITHUB_PATH.

set -euo pipefail

fail() {
  echo "::error::git-attributed: $1" >&2
  exit 1
}

version="${ATTRIBUTED_VERSION:-}"
printf '%s' "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' ||
  fail "version must be a release tag such as v0.3.0, got '$version'"

case "${RUNNER_OS:-}:${RUNNER_ARCH:-}" in
Linux:X64) os=linux arch=amd64 ;;
Linux:ARM64) os=linux arch=arm64 ;;
macOS:X64) os=darwin arch=amd64 ;;
macOS:ARM64) os=darwin arch=arm64 ;;
*) fail "unsupported runner ${RUNNER_OS:-unknown} ${RUNNER_ARCH:-unknown}; use Linux or macOS" ;;
esac

base="https://github.com/amichne/attributed/releases/download/$version"
archive="git-attributed_${version}_${os}_${arch}.tar.gz"
dir="$RUNNER_TEMP/git-attributed-action"
rm -rf "$dir"
mkdir -p "$dir/bin"

download() {
  curl -q -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 --retry 3 -o "$2" "$1"
}
download "$base/$archive" "$dir/$archive" || fail "could not download $archive"
download "$base/checksums.txt" "$dir/checksums.txt" || fail "could not download checksums.txt"

expected="$(awk -v name="$archive" '$2 == name || $2 == "*" name { print $1 }' "$dir/checksums.txt")"
printf '%s' "$expected" | grep -Eq '^[0-9a-fA-F]{64}$' || fail "checksums.txt has no entry for $archive"
if command -v sha256sum >/dev/null 2>&1; then
  actual="$(sha256sum "$dir/$archive" | awk '{ print $1 }')"
else
  actual="$(shasum -a 256 "$dir/$archive" | awk '{ print $1 }')"
fi
[ "$actual" = "$expected" ] || fail "checksum mismatch for $archive"

if [ "${ATTRIBUTED_VERIFY_ATTESTATION:-true}" != false ]; then
  command -v gh >/dev/null 2>&1 || fail "gh is required to verify the build attestation; set verify-attestation: false to skip"
  gh attestation verify "$dir/$archive" --repo amichne/attributed >/dev/null ||
    fail "build provenance attestation did not verify for $archive"
fi

tar -xzf "$dir/$archive" -C "$dir/bin" git-attributed || fail "archive has no git-attributed binary"
[ "$("$dir/bin/git-attributed" version)" = "git-attributed $version" ] ||
  fail "binary does not report $version"
printf '%s\n' "$dir/bin" >>"$GITHUB_PATH"
echo "git-attributed $version installed"
