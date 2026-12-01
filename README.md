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
| Follows history | Attribution survives amend, rebase, reset, stash, and GitHub's squash and rebase merges |
| Plain Git | Notes live in `refs/notes/attributed`. No service, daemon, or network traffic of its own |
| Never blocks work | Commits land and agents keep working when annotation fails or the binary is missing |

Supported agents: Claude Code, Factory Droid, Codex, GitHub Copilot CLI and VS Code, and Devin. Hook files for Cursor, Windsurf, Grok, OpenCode, and Gemini CLI are in [`marketplace/harness`](marketplace/harness/README.md).

## Install

```bash
brew install amichne/tap/git-attributed
```

To upgrade, refresh the tap first, because Homebrew updates it at most once a day on its own: `brew update && brew upgrade --cask amichne/tap/git-attributed`.

Or, with Go 1.24 or later: `go install github.com/amichne/attributed/cmd/git-attributed@latest`. Release archives carry checksums and build provenance attestations.

## Quick start

In a repository:

```bash
git attributed setup
```

Setup selects every agent and the Git hooks, lets you adjust the selection, and confirms before writing. In CI or with `--yes` it installs without prompting. Then work with your agent, commit, and run `git attributed blame <file>`.

Notes are pushed with your commits. Add `--local-notes` to keep them on your machine.

GitHub runs no hooks when it squashes, rebases, or merges a pull request. Clones still resolve the commits it creates from the pull request's notes, including files main changed in the meantime. The first clone to pull such a commit writes its note and pushes it. To have GitHub write those notes instead, add the GitHub Action:

<!-- x-release-please-start-version -->
```yaml
on:
  pull_request:
    types: [closed]
permissions:
  contents: write
jobs:
  notes:
    if: github.event.pull_request.merged
    runs-on: ubuntu-latest
    steps:
      - uses: amichne/attributed@v0.5.0
```
<!-- x-release-please-end -->

`git attributed setup --workflow` writes this file. [Merges on GitHub](https://attributed.michne.com/git#merges-on-github) covers what it checks and its inputs.

## Development

```bash
go test ./...
go build -o git-attributed ./cmd/git-attributed && ATTRIBUTED_BIN=./git-attributed bash scripts/smoke.sh
zizmor .
```

Pull request titles follow [Conventional Commits](https://www.conventionalcommits.org/). [release-please](https://github.com/googleapis/release-please) turns them into a release pull request; merging it publishes the release, GoReleaser builds the archives and updates the Homebrew cask, and the release workflow then moves this repository's own attribution workflow to the new action release. `bash scripts/cask-smoke.sh` installs that cask from a local mirror.

`marketplace/` and `commands/` are generated from `integrations/`; see the [projection guide](tools/projection/README.md). `vhs docs/assets/blame.tape` re-records the demo.

## License

[MIT](LICENSE). Attributed derives from [git-byline](https://github.com/comarch/git-byline) by Comarch S.A., also MIT, so copies keep the [upstream notice](LICENSE.upstream). `git attributed license` prints both notices.
