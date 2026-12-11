// Codex through its two programmatic surfaces, the app-server JSON-RPC
// protocol and the TypeScript SDK (which runs `codex exec --experimental-json`),
// with the hooks `git attributed setup` installed and Codex's own trust step.
import assert from "node:assert/strict";
import { test } from "node:test";

import { Codex } from "@openai/codex-sdk";

import { AppServer, type ThreadId, codexModel, codexScript, configureCodexProvider, trustHooksForUser, trustInstalledHooks } from "../src/codex.ts";
import { manifestField } from "../src/packages.ts";
import { runScenario } from "../src/harness.ts";
import { expectedBlame } from "../src/scenario.ts";

test(`codex app-server ${manifestField("@openai/codex", "version")} attributes each line to its author`, async () => {
  let server: AppServer | undefined;
  let threadId: ThreadId | undefined;
  const result = await runScenario(codexScript, {
    start: async ({ sandbox, model }) => {
      configureCodexProvider(sandbox, model.baseUrl);
      const started = await AppServer.start(sandbox);
      server = started;
      await trustInstalledHooks(started, sandbox.repo);
      const id = await started.startThread(sandbox.repo, codexModel);
      threadId = id;
      return {
        session: () => id,
        run: async (prompt) => {
          const turn = await started.runTurn(id, prompt);
          assert.equal(turn.status, "completed", `turn ended ${turn.status}: ${JSON.stringify(turn.error)}`);
          assert.deepEqual(started.unexpected(), [], "codex app-server sent requests the test does not answer");
        },
      };
    },
    stop: async () => {
      await server?.stop();
      server = undefined;
    },
  });
  assert.ok(threadId !== undefined);
  assert.deepEqual(result.blame, expectedBlame({ agent: "codex", model: codexModel, session: threadId }));
});

test(`codex sdk ${manifestField("@openai/codex-sdk", "version")} attributes each line to its author`, async () => {
  const result = await runScenario(codexScript, {
    start: async ({ sandbox, model }) => {
      configureCodexProvider(sandbox, model.baseUrl);
      await trustHooksForUser(sandbox);
      // `env` replaces the SDK's inherited environment with the sandbox's.
      const codex = new Codex({ env: { ...sandbox.env } });
      const thread = codex.startThread({
        model: codexModel,
        workingDirectory: sandbox.repo,
        sandboxMode: "danger-full-access",
        approvalPolicy: "never",
      });
      return {
        session: () => {
          if (thread.id === null) throw new Error("codex sdk thread has no id after its turns");
          return thread.id;
        },
        run: async (prompt) => {
          const turn = await thread.run(prompt);
          const failed = turn.items.filter((item) => item.type === "error" || ("status" in item && item.status === "failed"));
          assert.deepEqual(failed, [], "codex sdk turn reported failed items");
        },
      };
    },
    stop: async () => undefined,
  });
  assert.deepEqual(result.blame, expectedBlame({ agent: "codex", model: codexModel, session: result.session }));
});
