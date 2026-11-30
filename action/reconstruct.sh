#!/usr/bin/env bash
# Writes attribution notes for the commits a forge created when it merged a
# pull request, then pushes refs/notes/attributed. Runs in a clone whose
# origin is the repository the pull request merged into, with
# git-attributed on PATH.
#
# Environment:
#   ATTRIBUTED_SOURCE     last commit of the pull request
#   ATTRIBUTED_TARGET     squash or merge commit, or last rebased commit
#   ATTRIBUTED_PR_NUMBER  pull request number, to fetch refs/pull/N/head
#   ATTRIBUTED_REMOTE_URL URL of origin
#   ATTRIBUTED_TOKEN      token for fetch and push; empty for local remotes
#   ATTRIBUTED_MODE       auto, squash, or rebase (default auto)
#   ATTRIBUTED_PUSH_ATTEMPTS  push attempts before giving up (default 3)

set -euo pipefail

fail() {
  echo "::error::git-attributed: $1" >&2
  exit 1
}

notice() {
  echo "::notice::git-attributed: $1"
}

source_commit="${ATTRIBUTED_SOURCE:?ATTRIBUTED_SOURCE is required}"
target_commit="${ATTRIBUTED_TARGET:?ATTRIBUTED_TARGET is required}"
remote_url="${ATTRIBUTED_REMOTE_URL:?ATTRIBUTED_REMOTE_URL is required}"
attempts="${ATTRIBUTED_PUSH_ATTEMPTS:-3}"
notes_ref=refs/notes/attributed
remote_notes_ref=refs/worktree/attributed/remote-notes

auth_header=""
if [ -n "${ATTRIBUTED_TOKEN:-}" ]; then
  # GitHub's Git endpoints take the token as HTTP basic auth, the same way
  # actions/checkout sends it. It goes on each remote call only, never
  # into the repository's config.
  auth_header="AUTHORIZATION: basic $(printf 'x-access-token:%s' "$ATTRIBUTED_TOKEN" | base64 | tr -d '\n')"
fi
unset ATTRIBUTED_TOKEN

remote_git() {
  if [ -n "$auth_header" ]; then
    GIT_CONFIG_COUNT=2 \
      GIT_CONFIG_KEY_0=http.extraheader GIT_CONFIG_VALUE_0="$auth_header" \
      GIT_CONFIG_KEY_1=credential.helper GIT_CONFIG_VALUE_1="" \
      git "$@"
  else
    git "$@"
  fi
}

# No hooks from the repository or the runner run in this clone.
hooks_dir="$(mktemp -d)"
git config --local core.hooksPath "$hooks_dir"
git config --local user.name git-attributed-ci
git config --local user.email git-attributed-ci@users.noreply.github.com
git remote set-url origin "$remote_url"

if ! git cat-file -e "$source_commit^{commit}" 2>/dev/null && [ -n "${ATTRIBUTED_PR_NUMBER:-}" ]; then
  remote_git fetch --quiet --no-tags origin "+refs/pull/$ATTRIBUTED_PR_NUMBER/head:refs/remotes/origin/attributed-pr-head" ||
    fail "could not fetch pull request $ATTRIBUTED_PR_NUMBER"
fi
git cat-file -e "$source_commit^{commit}" 2>/dev/null || fail "source commit $source_commit is not available"
git cat-file -e "$target_commit^{commit}" 2>/dev/null || fail "target commit $target_commit is not available"

if [ -z "$(remote_git ls-remote --refs origin "$notes_ref")" ]; then
  notice "origin has no $notes_ref; push notes from your clones first. Nothing to do."
  exit 0
fi
remote_git fetch --quiet --no-tags origin "+$notes_ref:$notes_ref" || fail "could not fetch $notes_ref"
fetched="$(git rev-parse "$notes_ref")"

git-attributed forge-merge --source "$source_commit" --target "$target_commit" --mode "${ATTRIBUTED_MODE:-auto}"

if [ "$(git rev-parse "$notes_ref")" = "$fetched" ]; then
  notice "no new notes to push"
  exit 0
fi

attempt=1
while ! remote_git push --quiet --no-verify origin "$notes_ref:$notes_ref"; do
  [ "$attempt" -lt "$attempts" ] || fail "could not push $notes_ref after $attempts attempts"
  attempt=$((attempt + 1))
  # Someone pushed notes since the fetch. Merge theirs the way the pre-push
  # hook does: remote notes may only add notes, and a conflict stops here.
  remote_git fetch --quiet --no-tags origin "+$notes_ref:$remote_notes_ref" || fail "could not fetch $notes_ref to merge"
  git-attributed merge-notes --remote origin || fail "remote notes conflict with the reconstructed notes"
done
echo "pushed $notes_ref"
