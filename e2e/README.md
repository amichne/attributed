# Agent end-to-end tests

These tests run released Codex and Copilot builds through their programmatic interfaces with the hooks `git attributed setup` installs, then check `git attributed blame` line by line. The model is a canned server on 127.0.0.1, so no test reaches a model service or needs a credential.

| Test | Agent build | Interface |
| --- | --- | --- |
| `codex app-server` | `@openai/codex` | `codex app-server` over stdio JSON-RPC |
| `codex sdk` | `@openai/codex-sdk`, which runs `@openai/codex` | `codex exec --experimental-json` |
| `copilot-sdk` | `@github/copilot-sdk` and the runtime it bundles | The SDK's stdio runtime with a BYOK provider |

`package-lock.json` pins every version, including each platform's native package.

## Run

```bash
go build -o /tmp/git-attributed ./cmd/git-attributed
cd e2e
npm ci --ignore-scripts
npm run typecheck
ATTRIBUTED_BIN=/tmp/git-attributed npm test
```

Set `E2E_KEEP_SANDBOX=1` to keep each test's home and repository for inspection.

## What runs

Each test creates a throwaway home and repository and runs `git attributed setup` in them. Codex also needs its hooks trusted, so the test makes the same two app-server calls Codex's `/hooks` screen makes: `hooks/list`, then `config/batchWrite`. Then:

1. Ada commits `calc.py`.
2. In turn 1, the agent inserts `mul()` into `calc.py` and creates `ops.py`.
3. Between turns, Ada edits the agent's `return a * b` line and appends `div()`.
4. In turn 2, the agent edits `sub()`'s return line, and a shell command writes `shell.txt`.
5. Ada commits.

`src/scenario.ts` gives the expected author of every line: Ada's lines, the agent's lines with agent, model, and session ID, and the line Ada changed after the agent wrote it, as `human-override`. The session ID must equal the thread or session ID the agent's interface returned. `git attributed verify --deep` must report no issues.

The Copilot tests cover the three ways an application can configure hook loading. With `enableConfigDiscovery: true`, or with `hookDirectories` naming the `$COPILOT_HOME/hooks` folder that setup writes, every line is attributed as expected. With the SDK's default options, Copilot SDK 1.0.34 loads no hook files, so every line is Ada's. That last test fails if a later release changes the default.

The Copilot tests cover the runtime the SDK bundles, which its manifest names as `copilotCliVersion`. They do not run the standalone `copilot` CLI.

## Where the output types come from

`src/contracts.ts` holds the TypeScript types of `blame --json` and `verify --json`. It is generated from the Go types that write the JSON, so no hand-written copy can drift. After a change to one of those types, regenerate it from the repository root:

```bash
go test ./internal/app -run TestTypeScriptContracts -update-contracts
```

`go test ./...` fails when the file is stale, and `npm run typecheck` fails when a test reads a field that the binary does not print. To read another command's JSON, add its output to `readInTypeScript` in `internal/app/contracts_test.go`. `ATTRIBUTED_BIN` must come from the same commit as the tests.

## What keeps the run sealed

- **Inference goes to the canned model:** Each agent's provider configuration names only the canned server as its model endpoint. No credential exists in the sandbox for any other.
- **Scripted model:** Each reply is chosen from the request itself: the `[e2e-turn:<name>]` marker in the prompt and the number of tool results after it. A request the script does not cover gets HTTP 500 and fails the test. So does a call to a tool the agent did not offer, or a request count that differs from the script. So every model turn the agent took is accounted for.
- **Allowlisted environment:** Agents get only the variables in `src/sandbox.ts`. Tokens on the runner, such as `GITHUB_TOKEN`, never reach them. Copilot runs with `COPILOT_OFFLINE=true`, which turns off its network features.
- **Proxy guard:** Every proxy variable points at a local proxy that refuses and records each connection, and a test fails if the record is not empty. That covers traffic that honours proxy variables, which Codex's does: the guard caught Codex's plugin sync (github.com, chatgpt.com) and analytics (ab.chatgpt.com), so the Codex config turns both off. Neither affects tool calls or hooks.

## Updating a pinned version

Change the version in `package.json`, run `npm install --package-lock-only` and then `npm ci --ignore-scripts`, and run the tests. `codexModel` in `src/codex.ts` must stay in the model catalog bundled with Codex, because Codex offers `apply_patch` only to catalog models. If the slug leaves the catalog, the canned model reports that the agent did not offer `apply_patch`.
