# Attributed

**Line-level records of the code AI agents write, captured from the agents' own hooks and stored in Git.**

[![CI](https://github.com/amichne/attributed/actions/workflows/ci.yml/badge.svg)](https://github.com/amichne/attributed/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-266452)](LICENSE)
[![Go](https://img.shields.io/github/go-mod/go-version/amichne/attributed)](go.mod)
[![Docs](https://img.shields.io/badge/docs-attributed.michne.com-266452)](https://attributed.michne.com)

```text
$ git attributed blame math.py
human:ada                   1 | def add(a, b):
human:ada                   2 |     return a + b
ai:claude/claude-opus-5-5   3 |
ai:claude/claude-opus-5-5   4 | def mul(a, b):
ai:claude/claude-opus-5-5   5 |     return a * b
```

## How it works

Claude Code, Codex, Copilot, and the other supported agents call a hook before and after every file edit. Attributed stores the file as a Git blob at both points and takes the agent, model, and session from the hook event. When you commit, a Git hook replays those snapshots against the committed content and writes the attributed line ranges to a Git note on the commit.

Attribution comes from what the agent reported at edit time. Nothing is inferred from code style, commit messages, or a model, so the same edits and commit always produce the same note. Lines with no agent evidence belong to the commit author.

| Capability | What you get |
| --- | --- |
| Line-level attribution | Every line is human, AI with agent and model, or AI edited by a person |
| Per-session metrics | Lines each agent session added, deleted, kept, and had overwritten |
| Verifiable | Each note names the blob it describes; `git attributed verify` checks notes against commits |
| Follows history | Attribution survives amend, rebase, reset, stash, and GitHub's squash, rebase, and merge commits, with nothing installed on GitHub |
| Plain Git | Notes live in `refs/notes/attributed`. No service or daemon; notes move only with your own pulls and pushes |
| Never blocks work | Commits land and agents keep working when annotation fails or the binary is missing |

Supported agents: Claude Code, Factory Droid, Codex, GitHub Copilot CLI and VS Code, and Devin. Hook files for Cursor, Windsurf, Grok, OpenCode, and Gemini CLI are in [`marketplace/harness`](marketplace/harness/README.md).

## Install

```bash
brew install amichne/tap/git-attributed
```

To upgrade, refresh the tap first, because Homebrew updates it at most once a day on its own: `brew update && brew upgrade --cask amichne/tap/git-attributed`.

Or, with Go 1.24 or later: `go install github.com/amichne/attributed/cmd/git-attributed@latest`. Release archives carry checksums and build provenance attestations.

## Quick start

```bash
git attributed setup
```

Setup installs hooks for every supported agent and the Git hooks for your user, with no prompts. New clones pick up the Git hooks through Git's template directory, and the repository you run it in gets them at once. `--project` writes the hooks into the repository instead, to share with your team. Then work with your agent, commit, and run `git attributed blame <file>`.

Notes are pushed with your commits. Add `--local-notes` to keep them on your machine.

`git attributed hooks` lists every hook Attributed installed on the machine, in every repository, and `git attributed uninstall --everywhere` removes them all.

## Browse recent commits

```bash
git attributed ledger
git attributed ledger --limit 100 --filter attributed --harness codex
git attributed ledger --commit HEAD~3 --plain
```

The [ledger](docs/git.mdx#browse-commit-attribution) shows how many of the last 50 first-parent commits have attributed additions. Press **Tab** to cycle through all, attributed, and unattributed commits. Use **/** to search, **Enter** to inspect the AI and human line counts by commit, **Esc** to go back, and **q** to quit. Details also break down AI lines by model and harness. Commits without notes stay visible with unknown counts.

The viewer is optional. The first `ledger` invocation for each release uses `curl` to download the matching viewer from GitHub, verifies its SHA-256, and caches it for your user. Setup and hooks never install it.

## Merges on GitHub, with nothing installed on GitHub

GitHub runs no hooks when it squashes, rebases, or merges a pull request, so the commits it creates have no note. Comparable tools fix that on the server: [Git AI](https://usegitai.com/docs/cli/ci-workflows) and [Agent Blame](https://mesa.dev/blog/agentblame-deep-dive) each add a GitHub Actions workflow to every repository, which runs on merge and pushes rewritten notes, and Git AI's needs `contents: write`.

Attributed needs no workflow, token, or app. It identifies file content by blob, not by commit:

- A file in GitHub's commit that matches the pull request's version byte for byte takes that version's note as it is.
- A file main also changed is reconstructed: Git undoes main's changes to recover the pull request's content, and the result must hash to a blob a note recorded.
- Renamed files are followed through their earlier names.

The first clone to pull the merge writes the commit's note and pushes it, so later clones and tools that read the notes directly find it. [Merges on GitHub](https://attributed.michne.com/git#merges-on-github) has the details and limits.

## Development

```bash
go test ./...
go build -o git-attributed ./cmd/git-attributed && ATTRIBUTED_BIN=./git-attributed bash scripts/smoke.sh
zizmor .
```

To try the viewer from source, build both commands with `go build -o ./ ./cmd/...` and run `GIT_ATTRIBUTED_LEDGER="$PWD/git-attributed-ledger" ./git-attributed ledger`.

[`e2e/`](e2e/README.md) runs pinned Codex and Copilot releases against a canned local model and checks the attribution of every line.

Pull request titles follow [Conventional Commits](https://www.conventionalcommits.org/). [release-please](https://github.com/googleapis/release-please) turns them into a release pull request; merging it publishes the release, and GoReleaser builds the archives and updates the Homebrew cask. `bash scripts/cask-smoke.sh` installs that cask from a local mirror.

`marketplace/` and `commands/` are generated from `integrations/`; see the [projection guide](tools/projection/README.md). `vhs docs/assets/blame.tape` re-records the demo.

## License

[MIT](LICENSE). Attributed derives from [git-byline](https://github.com/comarch/git-byline) by Comarch S.A., also MIT, so copies keep the [upstream notice](LICENSE.upstream). `git attributed license` prints both notices.
