#!/usr/bin/env bash
# Smoke test for a built git-attributed binary.
#
# Drives the real product flow against a throwaway repository: hooks,
# checkpoints, annotation, blame, rebase and partial-commit regressions,
# path edge cases, linked worktrees, verification, note sharing, and a
# missing or damaged binary. Needs nothing beyond Git and POSIX tools.
#
# Usage: ATTRIBUTED_BIN=/path/to/git-attributed scripts/smoke.sh

set -euo pipefail

ATTRIBUTED_BIN="${ATTRIBUTED_BIN:-./git-attributed}"
[[ -n "$ATTRIBUTED_BIN" ]] || { echo "ATTRIBUTED_BIN is required" >&2; exit 2; }
[[ -x "$ATTRIBUTED_BIN" ]] || { echo "ATTRIBUTED_BIN is not executable: $ATTRIBUTED_BIN" >&2; exit 2; }

# Attribution prefix the portable-cursor preset records in notes.
AI_CURSOR="ai:cursor"

fail() {
  echo "SMOKE FAIL: $1" >&2
  exit 1
}

step() {
  echo "== $1"
}

# portable_json_check validates compact JSON output by required keys.
# Smoke runs on runners without Python, so key greps stand in for a parser.
require() {
  # require <description> <haystack> <needle>
  local description="$1" haystack="$2" needle="$3"
  case "$haystack" in
  *"$needle"*) ;;
  *)
    fail "$description: missing '$needle'"
    ;;
  esac
}

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT HUP INT TERM
BIN="$(cd "$(dirname "$ATTRIBUTED_BIN")" && pwd)/$(basename "$ATTRIBUTED_BIN")"

# Setup writes user-level agent hooks, the Git template, the hook ledger,
# and the global Git config, so every user location points into the
# throwaway directory.
export HOME="$WORK/home"
export XDG_CONFIG_HOME="$HOME/.config"
export XDG_STATE_HOME="$HOME/.local/state"
unset CODEX_HOME COPILOT_HOME GIT_CONFIG_GLOBAL
mkdir -p "$XDG_CONFIG_HOME/git"
: >"$XDG_CONFIG_HOME/git/config"

step "version"
require "version" "$("$BIN" version)" "git-attributed"

step "setup installs every agent and Git hook for the user"
SETUP="$WORK/setup"
git init -q -b main "$SETUP" || fail "git init setup"
(cd "$SETUP" && "$BIN" setup </dev/null >/dev/null) || fail "setup"
for hook in .claude/settings.json .factory/hooks.json .codex/hooks.json \
  .copilot/hooks/git-attributed.json .config/devin/config.json; do
  [[ -f "$HOME/$hook" ]] || fail "setup missing ~/$hook"
done
for hook in .git/hooks/post-commit .git/hooks/pre-push; do
  [[ -f "$SETUP/$hook" ]] || fail "setup missing $hook"
done
[[ ! -e "$SETUP/.claude" ]] || fail "setup wrote project agent hooks"
TEMPLATE="$(git config --global init.templateDir)" || fail "setup left init.templateDir unset"
[[ -f "$TEMPLATE/hooks/post-commit" ]] || fail "template missing post-commit"
CLONED="$WORK/cloned"
git init -q -b main "$CLONED" || fail "git init after setup"
[[ -f "$CLONED/.git/hooks/post-commit" ]] || fail "new repository missing template hooks"
require "setup rerun" "$(cd "$SETUP" && "$BIN" setup --yes </dev/null)" "hooks already installed"
(cd "$SETUP" && "$BIN" uninstall </dev/null >/dev/null) || fail "uninstall user hooks"
! git config --global init.templateDir >/dev/null || fail "uninstall left init.templateDir"
[[ ! -f "$SETUP/.git/hooks/post-commit" ]] || fail "uninstall left repository hooks"

step "the hook ledger lists every install, and one command removes them all"
(cd "$SETUP" && "$BIN" setup </dev/null >/dev/null) || fail "setup again"
LEDGER_PROJECT="$WORK/ledger-project"
git init -q -b main "$LEDGER_PROJECT" || fail "git init ledger project"
(cd "$LEDGER_PROJECT" && "$BIN" setup --project --agent claude </dev/null >/dev/null) || fail "setup --project for the ledger"
FROM_TEMPLATE="$WORK/from-template"
git init -q -b main "$FROM_TEMPLATE" || fail "git init from the template"
# The first commit runs the template's hooks, which record the repository.
git -C "$FROM_TEMPLATE" -c user.name=Smoke -c user.email=smoke@example.invalid \
  commit -q --allow-empty -m first || fail "first commit from the template"
HOOKS="$(cd "$WORK" && "$BIN" hooks)" || fail "hooks"
# Repository paths are listed resolved, and the temporary directory can
# sit behind a symlink, so match their last component.
for line in "claude hooks, user " "claude hooks, project " "Git template " \
  "Git hooks .*/setup$" "Git hooks .*/from-template$" "Git hooks .*/ledger-project$"; do
  grep -Eq "^installed +$line" <<<"$HOOKS" || fail "hooks does not list $line: $HOOKS"
done
(cd "$WORK" && "$BIN" uninstall --everywhere </dev/null >/dev/null) || fail "uninstall --everywhere"
require "hooks after uninstall --everywhere" "$(cd "$WORK" && "$BIN" hooks)" "no hooks installed"
! git config --global init.templateDir >/dev/null || fail "uninstall --everywhere left init.templateDir"
for hook in "$SETUP/.git/hooks/post-commit" "$FROM_TEMPLATE/.git/hooks/post-commit" \
  "$LEDGER_PROJECT/.git/hooks/post-commit" "$HOME/.copilot/hooks/git-attributed.json"; do
  [[ ! -f "$hook" ]] || fail "uninstall --everywhere left $hook"
done
! grep -q "managed-by git-attributed" "$LEDGER_PROJECT/.claude/settings.json" 2>/dev/null ||
  fail "uninstall --everywhere left project agent hooks"

step "setup --project installs every hook into the repository"
PROJECT="$WORK/project"
git init -q -b main "$PROJECT" || fail "git init project"
(cd "$PROJECT" && "$BIN" setup --project </dev/null >/dev/null) || fail "setup --project"
for hook in .claude/settings.json .factory/hooks.json .codex/hooks.json \
  .github/hooks/git-attributed.json .devin/hooks.v1.json .git/hooks/post-commit .git/hooks/pre-push; do
  [[ -f "$PROJECT/$hook" ]] || fail "setup --project missing $hook"
done

REPO="$WORK/repo"
git init -q -b main "$REPO" || fail "git init"
cd "$REPO"
git config user.name "Smoke Test"
git config user.email "smoke.test@example.invalid"
git config core.autocrlf false

step "install hooks preserves user content and stays idempotent"
mkdir -p .git/hooks
printf '#!/bin/sh\necho USER-HOOK-RAN\n' >.git/hooks/pre-commit
chmod +x .git/hooks/pre-commit
"$BIN" install-hooks --project --agent none >/dev/null || fail "install-hooks"
"$BIN" install-hooks --project --agent none >/dev/null || fail "install-hooks rerun"
grep -q "USER-HOOK-RAN" .git/hooks/pre-commit || fail "user hook lost"
grep -q "attributed" .git/hooks/post-commit || fail "managed post-commit missing"
[[ -f .git/hooks/pre-push ]] || fail "pre-push hook missing"

step "AI and human attribution through the commit hook"
printf 'ai alpha\nai beta\n' >app.txt
printf '%s' '{"transcript_path":"","session_id":"smoke-ai","tool_name":"Write","tool_input":{"file_path":"app.txt"},"model":"smoke-model"}' \
  | "$BIN" checkpoint claude --type ai --hook-input stdin >/dev/null || fail "ai checkpoint"
printf 'seed line\n' >seed.txt
printf '%s' '{"transcript_path":"","session_id":"smoke-human","tool_name":"Edit","tool_input":{"file_path":"seed.txt"}}' \
  | "$BIN" checkpoint droid --type human --hook-input stdin >/dev/null || fail "human checkpoint"
git add -A
git commit -qm "feat: ai and human" || fail "first commit"
BLAME="$("$BIN" blame app.txt)"
require "ai blame" "$BLAME" "ai:claude/smoke-model"
BLAME="$("$BIN" blame seed.txt)"
require "human blame" "$BLAME" "human:smoke.test"
"$BIN" verify >/dev/null || fail "verify after first commit"

step "partial commit keeps excluded provenance"
printf 'p1\n' >p1.txt
printf '%s' '{"transcript_path":"","session_id":"p1","tool_name":"Write","tool_input":{"file_path":"p1.txt"},"model":"m"}' \
  | "$BIN" checkpoint claude --type ai --hook-input stdin >/dev/null || fail "p1 checkpoint"
printf 'p2\n' >p2.txt
printf '%s' '{"transcript_path":"","session_id":"p2","tool_name":"Write","tool_input":{"file_path":"p2.txt"},"model":"m"}' \
  | "$BIN" checkpoint claude --type ai --hook-input stdin >/dev/null || fail "p2 checkpoint"
git add p1.txt
git commit -qm "feat: only p1" || fail "partial commit"
git add p2.txt
git commit -qm "feat: p2 now" || fail "second partial commit"
BLAME="$("$BIN" blame p2.txt)"
require "partial commit provenance" "$BLAME" "ai:claude/m"

step "rebase keeps attribution and the next commit annotates"
git checkout -q -b feat || fail "branch feat"
printf 'f1 line\n' >f1.txt
printf '%s' '{"transcript_path":"","session_id":"f1","tool_name":"Write","tool_input":{"file_path":"f1.txt"},"model":"m"}' \
  | "$BIN" checkpoint claude --type ai --hook-input stdin >/dev/null || fail "f1 checkpoint"
git add -A
git commit -qm "feat: f1" || fail "f1 commit"
git checkout -q main || fail "back to main"
printf 'main work\n' >mw.txt
git add -A
git commit -qm "feat: main work" || fail "main work commit"
git checkout -q feat || fail "back to feat"
git rebase -q main || fail "rebase"
BLAME="$("$BIN" blame f1.txt)"
require "rebase attribution" "$BLAME" "ai:claude/m"
printf 'f2 line\n' >f2.txt
printf '%s' '{"transcript_path":"","session_id":"f2","tool_name":"Write","tool_input":{"file_path":"f2.txt"},"model":"m"}' \
  | "$BIN" checkpoint claude --type ai --hook-input stdin >/dev/null || fail "f2 checkpoint"
git add -A
git commit -qm "feat: f2 after rebase" || fail "commit after rebase"
BLAME="$("$BIN" blame f2.txt)"
require "commit after rebase" "$BLAME" "ai:claude/m"
"$BIN" verify >/dev/null || fail "verify after rebase"
git checkout -q main || fail "back to main for merge"
git merge -q --no-ff -m "merge feat" feat || fail "merge"

step "portable special paths"
mkdir -p "dir with spaces/nested" "żółć" "dir(paren)" "dir#hash" "dir\$dollar"
printf 'space content\n' >"dir with spaces/nested/some file.txt"
printf 'unicode content\n' >"żółć/zażółć gęślą jaźń.txt"
printf 'paren content\n' >"dir(paren)/(f).txt"
printf 'hash content\n' >"dir#hash/f#ile.txt"
printf 'dollar content\n' >'dir$dollar/$file.txt'
printf '%s' '{"sessionId":"sp","toolName":"str_replace_based_edit","filePath":"dir with spaces/nested/some file.txt"}' \
  | "$BIN" checkpoint portable-cursor --type ai --hook-input stdin >/dev/null || fail "cursor checkpoint"
printf '%s' '{"sessionId":"sp2","toolName":"str_replace_based_edit","filePath":"żółć/zażółć gęślą jaźń.txt"}' \
  | "$BIN" checkpoint portable-cursor --type ai --hook-input stdin >/dev/null || fail "cursor unicode checkpoint"
printf 'a\r\nb\r\n' >crlf.txt
printf '%s' '{"sessionId":"sp3","toolName":"str_replace_based_edit","filePath":"crlf.txt"}' \
  | "$BIN" checkpoint portable-cursor --type ai --hook-input stdin >/dev/null || fail "cursor crlf checkpoint"
git add -A
git commit -qm "feat: special paths" || fail "special paths commit"
BLAME="$("$BIN" blame "dir with spaces/nested/some file.txt")"
require "space path blame" "$BLAME" "$AI_CURSOR"
BLAME="$("$BIN" blame "żółć/zażółć gęślą jaźń.txt")"
require "unicode path blame" "$BLAME" "$AI_CURSOR"
BLAME="$("$BIN" blame crlf.txt)"
require "crlf blame" "$BLAME" "$AI_CURSOR"

step "cwd-relative blame from a subdirectory"
cd "dir with spaces" || fail "cd subdir"
BLAME="$("$BIN" blame "nested/some file.txt")"
require "cwd-relative blame" "$BLAME" "$AI_CURSOR"
BLAME="$("$BIN" blame "dir with spaces/nested/some file.txt")"
require "root-relative blame" "$BLAME" "$AI_CURSOR"
cd "$REPO" || fail "cd back"

step "agent hook in the main checkout records edits in linked worktrees"
printf '.worktrees/\n' >>.git/info/exclude
git worktree add -q .worktrees/wt -b wt-nested || fail "nested worktree"
git worktree add -q "$WORK/wt-sibling" -b wt-sibling || fail "sibling worktree"
for WT in "$REPO/.worktrees/wt" "$WORK/wt-sibling"; do
  # The native binary reads the payload path, so Git Bash paths need converting.
  WT_FILE="$WT/wt.txt"
  if command -v cygpath >/dev/null 2>&1; then
    WT_FILE="$(cygpath -m "$WT_FILE")"
  fi
  PAYLOAD="$(printf '{"transcript_path":"","session_id":"wt","model":"wt-model","tool_name":"Edit","tool_input":{"file_path":"%s"}}' "$WT_FILE")"
  printf 'wt base\n' >"$WT/wt.txt"
  WARN="$(printf '%s' "$PAYLOAD" | "$BIN" checkpoint portable-factory --type human --hook-input stdin 2>&1 >/dev/null)" ||
    fail "worktree human checkpoint"
  [[ -z "$WARN" ]] || fail "worktree human checkpoint warned: $WARN"
  printf 'wt base\nwt agent\n' >"$WT/wt.txt"
  WARN="$(printf '%s' "$PAYLOAD" | "$BIN" checkpoint portable-factory --type ai --hook-input stdin 2>&1 >/dev/null)" ||
    fail "worktree ai checkpoint"
  [[ -z "$WARN" ]] || fail "worktree ai checkpoint warned: $WARN"
  git -C "$WT" add wt.txt || fail "worktree add"
  git -C "$WT" commit -qm "feat: agent line in a worktree" || fail "worktree commit"
  BLAME="$(cd "$WT" && "$BIN" blame wt.txt)"
  require "linked worktree blame" "$BLAME" "ai:factory/wt-model"
done

step "a commit inside a shell command, an amend, and a new branch keep the agent's lines"
WINDOW="$WORK/window"
git init -q "$WINDOW"
git -C "$WINDOW" config user.name "Smoke Test"
git -C "$WINDOW" config user.email "smoke@example.invalid"
(cd "$WINDOW" && "$BIN" install-hooks --project --agent claude >/dev/null) || fail "window install-hooks"
# shell_event TYPE ID records the start (human) or the end (ai) of a command.
shell_event() {
  printf '{"session_id":"w","transcript_path":"","tool_name":"Bash","tool_use_id":"%s"}' "$2" |
    (cd "$WINDOW" && "$BIN" checkpoint claude --type "$1" --hook-input stdin) || fail "shell $1 checkpoint"
}
echo base >"$WINDOW/a.txt"
git -C "$WINDOW" add a.txt
git -C "$WINDOW" commit -qm base || fail "window base commit"
shell_event human denied
echo "written by a person" >>"$WINDOW/a.txt"
git -C "$WINDOW" commit -qam person || fail "window person commit"
shell_event human b1
echo "committed by the command" >>"$WINDOW/a.txt"
git -C "$WINDOW" commit -qam command || fail "window commit"
shell_event ai b1
shell_event human b2
echo "amended later" >>"$WINDOW/a.txt"
shell_event ai b2
AMEND_OUT="$(git -C "$WINDOW" commit -qa --amend -m amended 2>&1)" || fail "window amend: $AMEND_OUT"
[[ "$AMEND_OUT" != *warning* ]] || fail "the amend warned: $AMEND_OUT"
BLAME="$(cd "$WINDOW" && "$BIN" blame a.txt)"
require "person after a denied command" "$(grep "written by a person" <<<"$BLAME")" "human:smoke"
require "commit inside a command" "$(grep "committed by the command" <<<"$BLAME")" "ai:claude/"
require "amend after an edit" "$(grep "amended later" <<<"$BLAME")" "ai:claude/"
shell_event human b3
echo "written before the branch" >>"$WINDOW/a.txt"
shell_event ai b3
git -C "$WINDOW" checkout -qb topic || fail "window new branch"
BRANCH_OUT="$(git -C "$WINDOW" commit -qam branch 2>&1)" || fail "window branch commit: $BRANCH_OUT"
[[ "$BRANCH_OUT" != *warning* ]] || fail "the commit on a new branch warned: $BRANCH_OUT"
require "commit on a new branch" "$(cd "$WINDOW" && "$BIN" blame a.txt | grep "written before the branch")" "ai:claude/"

step "verification, interop exports, and removed commands"
"$BIN" verify --deep >/dev/null || fail "verify deep"
"$BIN" export --format gitai | grep -q '"schema_version":"authorship/3.0.0"' || fail "export gitai"
"$BIN" export --format agent-trace | grep -q '"vcs"' || fail "export agent-trace"
for removed in dashboard stats check disclosure ci update; do
  set +e
  "$BIN" "$removed" >/dev/null 2>&1
  status=$?
  set -e
  [[ "$status" -eq 2 ]] || fail "removed command $removed exited $status, want 2"
done

step "notes follow an ordinary push"
git init -q --bare "$WORK/remote.git" || fail "bare remote"
# Receiving a push can start a detached gc that repacks and deletes loose
# objects while a later step reads them. Keep the remote's objects stable.
git --git-dir="$WORK/remote.git" config receive.autogc false || fail "remote receive.autogc"
git remote add origin "$WORK/remote.git" || fail "remote add"
git push -q origin main || fail "push main"
git --git-dir="$WORK/remote.git" notes --ref=attributed list >/dev/null || fail "notes list"
NOTES_COUNT="$(git --git-dir="$WORK/remote.git" notes --ref=attributed list | wc -l | tr -d ' ')"
[[ "$NOTES_COUNT" -ge 1 ]] || fail "notes missing on remote: $NOTES_COUNT"

step "pre-push merges notes another clone pushed"
# The other clone plays a teammate. An empty template keeps
# hooks from a user-level Git template out of it. --no-local fetches through
# the file transport instead of copying loose objects, so a background gc in
# the remote cannot make the clone read a vanished object.
OTHER="$WORK/other"
git clone -q --no-local --template= "$WORK/remote.git" "$OTHER" || fail "clone other"
git -C "$OTHER" config user.name "Other Clone"
git -C "$OTHER" config user.email "other.clone@example.invalid"
git -C "$OTHER" config core.autocrlf false
git -C "$OTHER" fetch -q origin refs/notes/attributed:refs/notes/attributed || fail "other fetch notes"
git -C "$OTHER" checkout -q -b side || fail "other side branch"
printf 'side\n' >"$OTHER/side.txt"
git -C "$OTHER" add side.txt
git -C "$OTHER" commit -qm "feat: side" || fail "other side commit"
SIDE="$(git -C "$OTHER" rev-parse HEAD)"
git -C "$OTHER" notes --ref=attributed add -m "other clone note" "$SIDE" || fail "other note"
git -C "$OTHER" push -q origin side refs/notes/attributed || fail "other push"
printf 'merge line\n' >merge.txt
printf '%s' '{"transcript_path":"","session_id":"m1","tool_name":"Write","tool_input":{"file_path":"merge.txt"},"model":"m"}' \
  | "$BIN" checkpoint claude --type ai --hook-input stdin >/dev/null || fail "merge checkpoint"
git add merge.txt
git commit -qm "feat: after other clone" || fail "commit after other clone"
MERGED="$(git rev-parse HEAD)"
PUSH_OUT="$(git push -q origin main 2>&1)" || fail "push with diverged notes: $PUSH_OUT"
require "notes merge message" "$PUSH_OUT" "git-attributed: merged remote attribution notes, 1 added"
require "merged local notes" "$(git notes --ref=attributed list)" "$SIDE"
REMOTE_NOTES="$(git --git-dir="$WORK/remote.git" notes --ref=attributed list)"
require "other clone note on remote" "$REMOTE_NOTES" "$SIDE"
require "new note on remote" "$REMOTE_NOTES" "$MERGED"
if git show-ref --verify --quiet refs/worktree/attributed/remote-notes; then
  fail "fetched notes ref left behind"
fi

step "pre-push fast-forwards notes that are behind"
git -C "$OTHER" fetch -q origin refs/notes/attributed:refs/notes/attributed || fail "other fetch merged notes"
printf 'side two\n' >>"$OTHER/side.txt"
git -C "$OTHER" commit -qam "feat: side two" || fail "other second commit"
SIDE_TWO="$(git -C "$OTHER" rev-parse HEAD)"
git -C "$OTHER" notes --ref=attributed add -m "other clone second note" "$SIDE_TWO" || fail "other second note"
git -C "$OTHER" push -q origin side refs/notes/attributed || fail "other second push"
PUSH_OUT="$(git push -q origin HEAD:refs/heads/notes-behind 2>&1)" || fail "push with notes behind: $PUSH_OUT"
require "notes fast-forward message" "$PUSH_OUT" "git-attributed: updated attribution notes from the remote, 1 added"
[[ "$(git rev-parse refs/notes/attributed)" == "$(git --git-dir="$WORK/remote.git" rev-parse refs/notes/attributed)" ]] ||
  fail "local notes did not fast-forward to the remote"

step "conflicting notes stop the push and change nothing"
# --no-verify sends the commit without its note, then the other clone writes
# a different note for it. Both sides now added a note for one commit.
printf 'conflict line\n' >conflict.txt
git add conflict.txt
git commit -qm "feat: note on both sides" || fail "commit before conflict"
CONFLICTED="$(git rev-parse HEAD)"
git push -q --no-verify origin main || fail "push branch without notes"
git -C "$OTHER" fetch -q origin main refs/notes/attributed:refs/notes/attributed || fail "other fetch main"
git -C "$OTHER" notes --ref=attributed add -m "conflicting note" "$CONFLICTED" || fail "conflicting note"
git -C "$OTHER" push -q origin refs/notes/attributed || fail "other push conflicting note"
printf 'after conflict\n' >>conflict.txt
git commit -qam "feat: push after conflict" || fail "commit after conflict"
REMOTE_NOTES="$(git --git-dir="$WORK/remote.git" rev-parse refs/notes/attributed)"
REMOTE_MAIN="$(git --git-dir="$WORK/remote.git" rev-parse refs/heads/main)"
LOCAL_NOTES="$(git rev-parse refs/notes/attributed)"
if PUSH_OUT="$(git push -q origin main 2>&1)"; then
  fail "push went through conflicting notes"
fi
require "conflict names the commit" "$PUSH_OUT" "differ for commit $CONFLICTED"
require "conflict help" "$PUSH_OUT" \
  'git -c fetch.fsckObjects=true fetch --no-tags --refmap= "$(git remote get-url --push origin)" +refs/notes/attributed:refs/notes/attributed-remote'
[[ "$(git rev-parse refs/notes/attributed)" == "$LOCAL_NOTES" ]] || fail "conflict changed local notes"
[[ "$(git --git-dir="$WORK/remote.git" rev-parse refs/notes/attributed)" == "$REMOTE_NOTES" ]] ||
  fail "conflict changed remote notes"
[[ "$(git --git-dir="$WORK/remote.git" rev-parse refs/heads/main)" == "$REMOTE_MAIN" ]] ||
  fail "branch went out despite the notes conflict"
if git show-ref --verify --quiet refs/worktree/attributed/remote-notes; then
  fail "fetched notes ref left behind after conflict"
fi
if git rev-parse --verify --quiet NOTES_MERGE_PARTIAL >/dev/null; then
  fail "conflict left a notes merge in progress"
fi

step "the printed manual steps resolve the conflict"
# A notes fetch refspec makes a plain fetch of the notes overwrite the local
# ones, so the printed fetch must keep them.
git config --add remote.origin.fetch '+refs/notes/*:refs/notes/*'
KEPT_NOTE="$(git notes --ref=attributed show "$CONFLICTED")"
OUT="$(git -c fetch.fsckObjects=true fetch --no-tags --refmap= "$(git remote get-url --push origin)" \
  +refs/notes/attributed:refs/notes/attributed-remote 2>&1)" || fail "manual notes fetch: $OUT"
[[ "$(git rev-parse refs/notes/attributed)" == "$LOCAL_NOTES" ]] || fail "manual fetch replaced local notes"
[[ "$(git notes --ref=refs/notes/attributed-remote show "$CONFLICTED")" == "conflicting note" ]] ||
  fail "compare step did not show the remote note"
if git notes --ref=refs/notes/attributed merge --strategy=manual refs/notes/attributed-remote >/dev/null 2>&1; then
  fail "manual notes merge did not stop at the conflict"
fi
MERGE_DIR="$(git rev-parse --git-path NOTES_MERGE_WORKTREE)"
[[ -f "$MERGE_DIR/$CONFLICTED" ]] || fail "manual notes merge did not name the conflicted commit"
# Keep the local note, like a reviewer who checked both sides.
git notes --ref=refs/notes/attributed show "$CONFLICTED" >"$MERGE_DIR/$CONFLICTED" || fail "resolve conflict"
git notes --ref=refs/notes/attributed merge --commit || fail "commit manual notes merge"
git update-ref -d refs/notes/attributed-remote || fail "remove fetched notes"
PUSH_OUT="$(git push -q origin main 2>&1)" || fail "push after manual notes merge: $PUSH_OUT"
[[ "$(git --git-dir="$WORK/remote.git" rev-parse refs/heads/main)" == "$(git rev-parse HEAD)" ]] ||
  fail "branch did not go out after the manual merge"
[[ "$(git --git-dir="$WORK/remote.git" rev-parse refs/notes/attributed)" == "$(git rev-parse refs/notes/attributed)" ]] ||
  fail "notes did not go out after the manual merge"
[[ "$(git --git-dir="$WORK/remote.git" notes --ref=attributed show "$CONFLICTED")" == "$KEPT_NOTE" ]] ||
  fail "manual merge lost the kept note"

step "a remote rewrite of a local note stops the push"
# git notes merge would take this change, because only the remote side
# touched the note. git-attributed never replaces an existing note on its own.
MERGED_NOTE="$(git notes --ref=attributed show "$MERGED")"
git -C "$OTHER" fetch -q origin refs/notes/attributed:refs/notes/attributed || fail "other fetch resolved notes"
git -C "$OTHER" notes --ref=attributed add -f -m "rewritten note" "$MERGED" || fail "rewrite note"
git -C "$OTHER" push -q origin refs/notes/attributed || fail "other push rewritten note"
if PUSH_OUT="$(git push -q origin HEAD:refs/heads/notes-rewritten 2>&1)"; then
  fail "push went through a rewritten note"
fi
require "rewrite names the commit" "$PUSH_OUT" "differ for commit $MERGED"
[[ "$(git notes --ref=attributed show "$MERGED")" == "$MERGED_NOTE" ]] || fail "remote rewrite replaced the local note"
if git --git-dir="$WORK/remote.git" show-ref --verify --quiet refs/heads/notes-rewritten; then
  fail "branch went out despite the rewritten note"
fi
if git show-ref --verify --quiet refs/worktree/attributed/remote-notes; then
  fail "fetched notes ref left behind after the rewrite"
fi

# forge_merge_case has a forge merge a pull request by <method> (squash,
# rebase, or merge) while main moves, in a clone with no hooks, so the
# commits the forge creates get no notes, as on GitHub. The pull request's
# notes went out with its branch, which the forge then deletes. With <main_change> other-file, the
# forge's own commit moved another file, so the merged file matches the
# pull request's notes exactly. With same-file, a teammate changed the
# first line of the same file on main, so clones reconstruct the pull
# request's content to resolve it. With rename, a teammate renamed the file
# on main, so the merged file holds the pull request's content under a
# name its notes never recorded.
forge_merge_case() {
  local method="$1" main_change="$2" dir="$WORK/forge-$1-$2"
  local label="forge $method $main_change"
  mkdir -p "$dir"
  git init -q --bare -b main "$dir/remote.git" || fail "$label: bare remote"
  git clone -q --no-local --template= "$dir/remote.git" "$dir/dev" 2>/dev/null || fail "$label: clone dev"
  git -C "$dir/dev" config user.name "Dev"
  git -C "$dir/dev" config user.email "dev@example.invalid"
  (cd "$dir/dev" && "$BIN" install-hooks --project --agent none >/dev/null) || fail "$label: dev hooks"
  printf 'human top\nhuman middle\nhuman base\n' >"$dir/dev/app.txt"
  git -C "$dir/dev" add app.txt
  git -C "$dir/dev" commit -qm base || fail "$label: base commit"
  git -C "$dir/dev" push -q origin main || fail "$label: push base"
  git -C "$dir/dev" switch -q -c feature
  local line
  for line in "ai one" "ai two"; do
    printf '%s\n' "$line" >>"$dir/dev/app.txt"
    (cd "$dir/dev" && printf '%s' '{"transcript_path":"","session_id":"noact","tool_name":"Edit","tool_input":{"file_path":"app.txt"},"model":"noact-model"}' |
      "$BIN" checkpoint claude --type ai --hook-input stdin >/dev/null) || fail "$label: checkpoint"
    git -C "$dir/dev" commit -qam "$line" || fail "$label: feature commit"
  done
  git -C "$dir/dev" push -q origin feature || fail "$label: push feature"
  local feature
  feature="$(git -C "$dir/dev" rev-parse feature)"
  git -C "$dir/dev" switch -q main
  local file=app.txt
  if [[ "$main_change" == same-file ]]; then
    printf 'human top, edited on main\nhuman middle\nhuman base\n' >"$dir/dev/app.txt"
    git -C "$dir/dev" commit -qam "main edits app.txt" || fail "$label: main edit"
    git -C "$dir/dev" push -q origin main || fail "$label: push main edit"
  elif [[ "$main_change" == rename ]]; then
    git -C "$dir/dev" mv app.txt moved.txt
    git -C "$dir/dev" commit -qm "main renames app.txt" || fail "$label: main rename"
    git -C "$dir/dev" push -q origin main || fail "$label: push main rename"
    file=moved.txt
  fi

  git clone -q --no-local --template= "$dir/remote.git" "$dir/server" 2>/dev/null || fail "$label: clone server"
  git -C "$dir/server" config user.name "Forge"
  git -C "$dir/server" config user.email "forge@example.invalid"
  if [[ "$main_change" == other-file ]]; then
    printf 'main moved\n' >"$dir/server/other.txt"
    git -C "$dir/server" add other.txt
    git -C "$dir/server" commit -qm "main moved" || fail "$label: main moved"
  fi
  case "$method" in
  squash)
    git -C "$dir/server" merge -q --squash origin/feature >/dev/null || fail "$label: squash merge"
    git -C "$dir/server" commit -qm "feature (#1)" || fail "$label: squash commit"
    ;;
  rebase)
    git -C "$dir/server" switch -q -c rebased origin/feature
    git -C "$dir/server" rebase -q --force-rebase main || fail "$label: forge rebase"
    git -C "$dir/server" switch -q main
    git -C "$dir/server" merge -q --ff-only rebased || fail "$label: rebase fast-forward"
    ;;
  merge)
    git -C "$dir/server" merge -q --no-ff -m "Merge pull request #1" origin/feature || fail "$label: merge commit"
    ;;
  esac
  git -C "$dir/server" push -q origin main || fail "$label: forge push"
  git -C "$dir/server" push -q origin :feature || fail "$label: delete feature"
  local merged
  merged="$(git -C "$dir/server" rev-parse HEAD)"
  if git --git-dir="$dir/remote.git" notes --ref=attributed show "$merged" >/dev/null 2>&1; then
    fail "$label: the forge's commit has a note, so this case tests nothing"
  fi

  git clone -q --no-local --template= "$dir/remote.git" "$dir/reader" 2>/dev/null || fail "$label: clone reader"
  # A merge commit keeps the pull request's commits as its second parent.
  if [[ "$method" != merge ]] && git -C "$dir/reader" rev-parse -q --verify "$feature^{commit}" >/dev/null; then
    fail "$label: the reader has the pull request's commits"
  fi
  (cd "$dir/reader" && "$BIN" fetch-notes >/dev/null) || fail "$label: reader fetch-notes"
  local blame
  blame="$(cd "$dir/reader" && "$BIN" blame "$file")" || fail "$label: reader blame"
  require "$label: squashed ai lines resolved" "$blame" "ai:claude/noact-model"
  if grep -q untracked <<<"$blame"; then
    fail "$label: reader blame marked squashed lines untracked: $blame"
  fi

  local out
  out="$(git -C "$dir/dev" pull -q --ff-only 2>&1)" || fail "$label: dev pull: $out"
  printf 'human three\n' >>"$dir/dev/$file"
  git -C "$dir/dev" commit -qam "human three" || fail "$label: commit after pull"
  blame="$(cd "$dir/dev" && "$BIN" blame "$file")" || fail "$label: blame after pull"
  require "$label: inherited ai lines after pull" "$blame" "ai:claude/noact-model"
  if grep -q untracked <<<"$blame"; then
    fail "$label: commit after pull marked inherited lines untracked: $blame"
  fi

  # The pull's notes fetch wrote notes for the forge's commits from the pull
  # request's notes and pushed them, so a tool that reads the notes ref
  # directly finds them. The commit that moved other.txt has no note to
  # resolve from, so it gets none.
  local forged=("$merged")
  if [[ "$method" == rebase ]]; then
    forged+=("$(git -C "$dir/dev" rev-parse "$merged^")")
  fi
  local commit note
  for commit in "${forged[@]}"; do
    note="$(git --git-dir="$dir/remote.git" notes --ref=attributed show "$commit" 2>/dev/null)" ||
      fail "$label: the remote has no backfilled note for $commit"
    require "$label: backfilled note names the session" "$note" '"session":"noact"'
  done
  if [[ "$main_change" == other-file ]]; then
    commit="$(git -C "$dir/dev" log -1 --format=%H -- other.txt)"
    if git --git-dir="$dir/remote.git" notes --ref=attributed show "$commit" >/dev/null 2>&1; then
      fail "$label: backfilled a note for the commit no note explains"
    fi
  fi
}

for method in squash rebase merge; do
  for main_change in other-file same-file rename; do
    step "a forge's $method resolves and gets a pushed note when main moved $main_change"
    forge_merge_case "$method" "$main_change"
  done
done

step "notes from a clone that may push only branches reach the other clones"
# The Git proxy of a Claude Code cloud session refuses refs/notes. The cloud
# clone shares its notes through a branch, and a clone that pulls the
# squash-merged work puts them on the notes ref.
CLOUD="$WORK/cloud"
mkdir -p "$CLOUD"
git init -q --bare -b main "$CLOUD/remote.git" || fail "cloud bare remote"
for name in dev cloud server; do
  git clone -q --no-local --template= "$CLOUD/remote.git" "$CLOUD/$name" 2>/dev/null || fail "cloud: clone $name"
  git -C "$CLOUD/$name" config user.name "$name"
  git -C "$CLOUD/$name" config user.email "$name@example.invalid"
done
(cd "$CLOUD/dev" && "$BIN" install-hooks --project --agent none >/dev/null) || fail "cloud: dev hooks"
(cd "$CLOUD/cloud" && "$BIN" install-hooks --project --agent none --notes-branch >/dev/null) || fail "cloud: cloud hooks"
printf 'human\n' >"$CLOUD/dev/app.txt"
git -C "$CLOUD/dev" add app.txt
git -C "$CLOUD/dev" commit -qm base || fail "cloud: base commit"
git -C "$CLOUD/dev" push -q -u origin main || fail "cloud: push base"
printf '#!/bin/sh\ncase "$1" in refs/heads/*) ;; *) exit 1 ;; esac\n' >"$CLOUD/remote.git/hooks/update"
chmod +x "$CLOUD/remote.git/hooks/update"
git -C "$CLOUD/cloud" pull -q origin main || fail "cloud: pull base"
git -C "$CLOUD/cloud" switch -q -c feature
printf 'human\nai\n' >"$CLOUD/cloud/app.txt"
(cd "$CLOUD/cloud" && printf '%s' '{"transcript_path":"","session_id":"cloud","tool_name":"Edit","tool_input":{"file_path":"app.txt"},"model":"cloud-model"}' |
  "$BIN" checkpoint claude --type ai --hook-input stdin >/dev/null) || fail "cloud: checkpoint"
git -C "$CLOUD/cloud" commit -qam feature || fail "cloud: feature commit"
CLOUD_OUT="$(git -C "$CLOUD/cloud" push -q origin feature 2>&1)" || fail "cloud: push feature: $CLOUD_OUT"
rm "$CLOUD/remote.git/hooks/update"
git -C "$CLOUD/server" fetch -q origin
git -C "$CLOUD/server" switch -q main 2>/dev/null || fail "cloud: server main"
git -C "$CLOUD/server" merge -q --squash origin/feature >/dev/null || fail "cloud: squash merge"
git -C "$CLOUD/server" commit -qm "feature (#1)" || fail "cloud: squash commit"
git -C "$CLOUD/server" push -q origin main || fail "cloud: forge push"
CLOUD_OUT="$(git -C "$CLOUD/dev" pull -q --ff-only 2>&1)" || fail "cloud: dev pull: $CLOUD_OUT"
CLOUD_BLAME="$(cd "$CLOUD/dev" && "$BIN" blame app.txt)" || fail "cloud: dev blame"
require "cloud ai line in another clone" "$CLOUD_BLAME" "ai:claude/cloud-model"
CLOUD_NOTE="$(git --git-dir="$CLOUD/remote.git" notes --ref=attributed show main 2>/dev/null)" ||
  fail "cloud: the notes ref has no note for the squash commit"
require "cloud session on the notes ref" "$CLOUD_NOTE" '"session":"cloud"'

step "a pull reads attribution from a commit message when the remote has no notes"
# The block is a published one, from a squash merge that kept the message of
# its commit. The clone that pulls it also shares the note it makes.
STATED="$WORK/stated"
mkdir -p "$STATED"
git init -q --bare -b main "$STATED/remote.git" || fail "stated bare remote"
for name in dev server; do
  git clone -q --no-local --template= "$STATED/remote.git" "$STATED/$name" 2>/dev/null || fail "stated: clone $name"
  git -C "$STATED/$name" config user.name "$name"
  git -C "$STATED/$name" config user.email "$name@example.invalid"
done
git -C "$STATED/server" commit -q --allow-empty -m base || fail "stated: base commit"
git -C "$STATED/server" push -q origin HEAD:main || fail "stated: push base"
git -C "$STATED/dev" pull -q origin main || fail "stated: pull base"
git -C "$STATED/dev" branch -q --set-upstream-to=origin/main || fail "stated: upstream"
(cd "$STATED/dev" && "$BIN" install-hooks --project --agent none >/dev/null) || fail "stated: dev hooks"
printf 'def add(a, b):\n    return a + b\n\ndef mul(a, b):\n    return a * b\n' >"$STATED/server/math.py"
git -C "$STATED/server" add math.py
git -C "$STATED/server" commit -q -F - <<'MESSAGE' || fail "stated: squash commit"
feat: add mul (#1)

* feat: add mul

Attributed: v1 200 H4sIAAAAAAAC/2WMTQqDMBCF9znFXGBCZsb8IHiLrrqbJAYXFQUV6
 e2r0K7K4/E23/tOmECrmhMUykuPOn4Hl/XY0KOHOs6L2YEdByRCcQ/qepHek6XQOZGn2X7f
 m/0T0BUBd9c0qMItJMrNhaDKneQQS0kUOaWYOVNSLUQRPMy6T3Z9AyEPlwL9wJbMB7z/hwa
 zAAAA

Co-authored-by: dev <dev@example.invalid>
MESSAGE
git -C "$STATED/server" push -q origin HEAD:main || fail "stated: forge push"
STATED_OUT="$(git -C "$STATED/dev" pull -q --ff-only 2>&1)" || fail "stated: dev pull: $STATED_OUT"
STATED_BLAME="$(cd "$STATED/dev" && "$BIN" blame math.py)" || fail "stated: dev blame"
require "human line from the message" "$STATED_BLAME" "human:ada"
require "agent line from the message" "$STATED_BLAME" "ai:claude/claude-opus-5-5"
STATED_NOTE="$(git --git-dir="$STATED/remote.git" notes --ref=attributed show main 2>/dev/null)" ||
  fail "stated: the notes ref has no note for the squash commit"
require "session from the message on the notes ref" "$STATED_NOTE" '"claude::demo"'

step "agents on separate branches push their notes at the same time"
# Each agent works in its own clone, starts from a different commit of main,
# and pushes while the others do. No push may fail or lose a note, whether the
# notes go to their own ref or to the notes branch.
for mode in ref branch; do
  if [[ "$mode" == branch ]]; then
    MODE_FLAG=--notes-branch
    MODE_REF=refs/heads/git-attributed/notes
  else
    MODE_FLAG=
    MODE_REF=refs/notes/attributed
  fi
  PARALLEL="$WORK/parallel-$mode"
  mkdir -p "$PARALLEL"
  git init -q --bare -b main "$PARALLEL/remote.git" || fail "parallel $mode: bare remote"
  git --git-dir="$PARALLEL/remote.git" config receive.autogc false
  git clone -q --no-local --template= "$PARALLEL/remote.git" "$PARALLEL/seed" 2>/dev/null || fail "parallel $mode: clone seed"
  git -C "$PARALLEL/seed" config user.name seed
  git -C "$PARALLEL/seed" config user.email seed@example.invalid
  for agent in 1 2 3 4 5 6; do
    printf '%s\n' "$agent" >"$PARALLEL/seed/main.txt"
    git -C "$PARALLEL/seed" add main.txt
    git -C "$PARALLEL/seed" commit -qm "main $agent" || fail "parallel $mode: main $agent"
    git -C "$PARALLEL/seed" push -q origin HEAD:main || fail "parallel $mode: push main $agent"
    AGENT="$PARALLEL/$agent"
    git clone -q --no-local --template= "$PARALLEL/remote.git" "$AGENT" || fail "parallel $mode: clone $agent"
    git -C "$AGENT" config user.name "agent $agent"
    git -C "$AGENT" config user.email "agent@example.invalid"
    (cd "$AGENT" && "$BIN" install-hooks --project --agent none ${MODE_FLAG:+"$MODE_FLAG"} >/dev/null) || fail "parallel $mode: hooks $agent"
    git -C "$AGENT" switch -q -c "work$agent"
    printf 'ai\n' >"$AGENT/agent.txt"
    (cd "$AGENT" && printf '%s' '{"transcript_path":"","session_id":"s","tool_name":"Write","tool_input":{"file_path":"agent.txt"},"model":"m"}' |
      "$BIN" checkpoint claude --type ai --hook-input stdin >/dev/null) || fail "parallel $mode: checkpoint $agent"
    git -C "$AGENT" add agent.txt
    git -C "$AGENT" commit -qm "work $agent" 2>/dev/null || fail "parallel $mode: commit $agent"
  done
  PUSHES=()
  for agent in 1 2 3 4 5 6; do
    git -C "$PARALLEL/$agent" push -q origin "work$agent" >"$PARALLEL/$agent.log" 2>&1 &
    PUSHES+=("$!")
  done
  for agent in 1 2 3 4 5 6; do
    wait "${PUSHES[$((agent - 1))]}" || fail "parallel $mode: push $agent: $(cat "$PARALLEL/$agent.log")"
  done
  PARALLEL_NOTES="$(git --git-dir="$PARALLEL/remote.git" ls-tree -r --name-only "$MODE_REF" | tr -d /)"
  for agent in 1 2 3 4 5 6; do
    require "$mode note of agent $agent" "$PARALLEL_NOTES" "$(git -C "$PARALLEL/$agent" rev-parse HEAD)"
  done
done

step "uninstall removes managed hooks only"
"$BIN" uninstall --project --agent none >/dev/null || fail "uninstall"
grep -q "USER-HOOK-RAN" .git/hooks/pre-commit || fail "user hook deleted"
if grep -q "attributed" .git/hooks/post-commit 2>/dev/null; then
  fail "managed block left in post-commit"
fi
[[ ! -f .git/hooks/pre-push ]] || fail "pre-push left behind"

step "a missing binary leaves Git and agent hooks quiet"
MOVABLE="$WORK/movable/git-attributed"
mkdir -p "$(dirname "$MOVABLE")"
cp "$BIN" "$MOVABLE"
QUIET="$WORK/quiet"
git init -q --bare "$WORK/quiet-remote.git"
git init -q "$QUIET"
git -C "$QUIET" config user.name "Smoke Test"
git -C "$QUIET" config user.email "smoke@example.invalid"
git -C "$QUIET" remote add origin "$WORK/quiet-remote.git"
(cd "$QUIET" && "$MOVABLE" install-hooks --project --agent claude >/dev/null) || fail "quiet install-hooks"
echo base >"$QUIET/a.txt"
git -C "$QUIET" add a.txt
git -C "$QUIET" commit -qm base >/dev/null || fail "quiet base commit"
rm "$MOVABLE"
QUIET_OUT="$({
  echo one >>"$QUIET/a.txt"
  git -C "$QUIET" commit -qam one
  git -C "$QUIET" commit -q --amend -m one-amended
  git -C "$QUIET" switch -q -c topic
  git -C "$QUIET" switch -q -
  git -C "$QUIET" push -q origin HEAD:refs/heads/quiet
} 2>&1)" || fail "Git failed without the binary: $QUIET_OUT"
[[ -z "$QUIET_OUT" ]] || fail "Git printed hook errors without the binary: $QUIET_OUT"
AGENT_HOOK="$(grep -o "command -v 'git-attributed'[^\"]*--type ai --hook-input stdin[^\"]*" "$QUIET/.claude/settings.json" | head -n 1)"
[[ -n "$AGENT_HOOK" ]] || fail "guarded Claude hook missing"
AGENT_OUT="$(cd "$QUIET" && printf '{}' | PATH="/usr/bin:/bin" sh -c "$AGENT_HOOK" 2>&1)" || fail "Claude hook failed without the binary: $AGENT_OUT"
[[ -z "$AGENT_OUT" ]] || fail "Claude hook printed without the binary: $AGENT_OUT"

step "a damaged binary never blocks an agent and its error stays visible"
# A shell runs a file the kernel cannot execute as a script, which exits 2,
# and an agent reads status 2 as an order to block the tool call.
BROKEN="$WORK/broken"
mkdir -p "$BROKEN"
printf 'damaged )\n' >"$BROKEN/git-attributed"
chmod +x "$BROKEN/git-attributed"
AGENT_STATUS=0
AGENT_OUT="$(cd "$QUIET" && printf '{}' | PATH="$BROKEN:/usr/bin:/bin" COPILOT_CLI='' sh -c "$AGENT_HOOK" 2>&1)" || AGENT_STATUS=$?
[[ "$AGENT_STATUS" == 1 && -n "$AGENT_OUT" ]] || fail "Claude hook with a damaged binary exited $AGENT_STATUS: $AGENT_OUT"
(cd "$QUIET" && printf '{}' | PATH="$BROKEN:/usr/bin:/bin" COPILOT_CLI=1 sh -c "$AGENT_HOOK" 2>/dev/null) ||
  fail "Copilot would deny a tool call when the binary is damaged"

step "annotation resumes when the binary returns"
cp "$BIN" "$MOVABLE"
echo two >>"$QUIET/a.txt"
RESUME_OUT="$(git -C "$QUIET" commit -qam two 2>&1)" || fail "commit after the binary returned: $RESUME_OUT"
require "resume warning" "$RESUME_OUT" "resuming attribution after commits that were not annotated"
STATUS="$(cd "$QUIET" && "$MOVABLE" status)"
require "resumed status" "$STATUS" "Annotation pending: false"
echo three >>"$QUIET/a.txt"
NEXT_OUT="$(git -C "$QUIET" commit -qam three 2>&1)" || fail "commit after resuming: $NEXT_OUT"
case "$NEXT_OUT" in *resuming*) fail "resumed twice: $NEXT_OUT" ;; esac
(cd "$QUIET" && "$MOVABLE" verify >/dev/null) || fail "verify after resuming"

step "hooks keep a package manager's stable symlink"
# Homebrew links bin/git-attributed to a versioned directory that an upgrade
# deletes. Hooks must record the symlink, not the versioned target.
VERSIONED="$WORK/brew/Cellar/git-attributed/0.1.0/bin/git-attributed"
STABLE="$WORK/brew/bin/git-attributed"
mkdir -p "$(dirname "$VERSIONED")" "$(dirname "$STABLE")"
cp "$BIN" "$VERSIONED"
ln -s "$VERSIONED" "$STABLE"
LINKED="$WORK/linked"
git init -q "$LINKED"
(cd "$LINKED" && PATH="$(dirname "$STABLE"):$PATH" git attributed install-hooks --project --agent none --local-notes >/dev/null) ||
  fail "install-hooks through a symlink"
grep -q "'$STABLE'" "$LINKED/.git/hooks/post-commit" || fail "post-commit does not use the stable symlink"
if grep -q "Cellar" "$LINKED/.git/hooks/post-commit"; then
  fail "post-commit recorded the versioned path"
fi

echo
echo "SMOKE OK"
