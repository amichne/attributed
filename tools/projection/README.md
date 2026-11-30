# Harness projection

`marketplace/` and `commands/` are generated from `integrations/`. Change the
source and regenerate; do not edit the generated files by hand.

| Owner | Contents |
| --- | --- |
| `integrations/Integrations.pkl` | Tool matchers and timeouts for Codex, Copilot, Cursor, Gemini CLI, Grok, and VS Code, the plugin manifest metadata, and the closed list of assets. |
| `integrations/assets/` | Setup commands, READMEs, the skill, the OpenCode plugin, and the Gemini command, at their output paths. `@@sha256:<path>@@` embeds the digest of another projected file. |
| `tools/projection/Schema.pkl` | Each provider's file shape, its `portable-<id>` preset, and how its hook command reaches the project root. |
| `tools/projection/Project.pkl` | The file plan: rendered hook files, both plugin manifests, the plugin license from `LICENSE.upstream`, and the assets. |
| `tools/projection/project.py` | Freezing, evaluation, sealing, the lock, publication, and the drift check. |

`git-attributed install-hooks` and `setup` write the Claude Code, Factory,
Codex, Copilot, and Devin hooks from Go in `internal/hooks`. The projection
does not own those hooks.

## Regenerate

The driver requires Pkl 0.33.0. To change an integration, edit its source,
then regenerate and check:

```sh
uv run --locked --script tools/projection/project.py publish --out /tmp/attributed-projection
rm -r marketplace commands
cp -R /tmp/attributed-projection/marketplace /tmp/attributed-projection/commands .
uv run --locked --script tools/projection/project.py check
```

The driver evaluates a frozen copy of the inputs, allowing only `pkl:` and
`file:` modules and `file:` and `prop:` resources, with a 60-second limit. It
renders seals as zeros, digests each referenced file, evaluates again with the
digests, and verifies that only the placeholders changed. It writes
`marketplace/projection-lock.json` with the source digest and every file
digest. Every failure prints `PROJECTION_REJECTED stage=<stage> code=<code>`.

## Publish marketplaces

`project.py publish --provider claude|factory|gemini --out DIR` writes the tree
for one provider branch, with its own `projection-lock.json`:

| Branch | Contents | Install |
| --- | --- | --- |
| `harness/claude` | `.claude-plugin/marketplace.json` and `plugins/git-attributed/` | `claude plugin marketplace add 'https://github.com/amichne/attributed.git#harness/claude'`, then `claude plugin install git-attributed@attributed` |
| `harness/factory` | `.factory-plugin/marketplace.json` and `plugins/git-attributed/` | Register the branch as a Factory plugin marketplace |
| `harness/gemini` | `gemini-extension.json`, `commands/git-attributed-setup.toml`, and `LICENSE` | `gemini extensions install https://github.com/amichne/attributed --ref harness/gemini` |

`.github/workflows/publish-marketplaces.yml` runs on each push to `main`. It
checks the committed projection, projects each provider tree, and runs
`tools/publish/publish.py`. The publisher accepts only the expected tree shape
for each branch, skips publication when `main` has moved past the projected
commit, and refuses a target branch that lacks a `Source-Commit` trailer or
would move backward. An unchanged tree produces no commit.
