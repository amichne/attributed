// Copilot through @github/copilot-sdk and the runtime it bundles, with a BYOK
// provider pointing at the canned model and the hooks `git attributed setup`
// installed in COPILOT_HOME.
import assert from "node:assert/strict";
import path from "node:path";
import { test } from "node:test";

import { CopilotClient, type CopilotSession, approveAll } from "@github/copilot-sdk";

import { runScenario, type Driver } from "../src/harness.ts";
import type { TurnScript } from "../src/model-server.ts";
import { manifestField } from "../src/packages.ts";
import type { Sandbox } from "../src/sandbox.ts";
import {
  agentTaggedLine,
  expectedBlame,
  expectedWithoutHooks,
  firstTurn,
  insertedByAgent,
  opsFile,
  secondTurn,
  shellCommand,
} from "../src/scenario.ts";

/** Any name works: Copilot BYOK sends it to the provider as given. */
const copilotModel = "canned-model";

/** The scenario in Copilot's tools, which take absolute paths. */
const copilotScript = (sandbox: Sandbox): readonly TurnScript[] => {
  const calc = path.join(sandbox.repo, "calc.py");
  return [
    {
      marker: firstTurn,
      replies: [
        {
          kind: "function-tool",
          name: "edit",
          args: { path: calc, old_str: "    return a + b\n", new_str: `    return a + b\n${insertedByAgent.join("\n")}\n` },
        },
        { kind: "function-tool", name: "create", args: { path: path.join(sandbox.repo, "ops.py"), file_text: `${opsFile.join("\n")}\n` } },
        { kind: "message", text: "Added mul() and ops.py." },
      ],
    },
    {
      marker: secondTurn,
      replies: [
        { kind: "function-tool", name: "edit", args: { path: calc, old_str: "    return a - b\n", new_str: `${agentTaggedLine}\n` } },
        { kind: "function-tool", name: "bash", args: { command: shellCommand, description: "Write shell.txt", mode: "sync", initial_wait: 30 } },
        { kind: "message", text: "Tagged sub() and wrote shell.txt." },
      ],
    },
  ];
};

/** Drives one Copilot SDK session; `discovery` is the host's enableConfigDiscovery choice. */
function copilotDriver(discovery: boolean): Driver {
  let client: CopilotClient | undefined;
  let session: CopilotSession | undefined;
  return {
    start: async ({ sandbox, model }) => {
      client = new CopilotClient({ env: { ...sandbox.env }, workingDirectory: sandbox.repo });
      const opened = await client.createSession({
        model: copilotModel,
        provider: { type: "openai", baseUrl: model.baseUrl, apiKey: "canned", wireApi: "completions" },
        onPermissionRequest: approveAll,
        workingDirectory: sandbox.repo,
        enableConfigDiscovery: discovery,
      });
      session = opened;
      return {
        session: () => opened.sessionId,
        run: async (prompt) => {
          const reply = await opened.sendAndWait({ prompt }, 120_000);
          assert.ok(reply !== undefined, "copilot session ended the turn without a reply");
        },
      };
    },
    stop: async () => {
      await session?.disconnect();
      session = undefined;
      await client?.stop();
      client = undefined;
    },
  };
}

// The SDK runs the Copilot runtime it bundles; its manifest names that version.
const runtime = `copilot-sdk ${manifestField("@github/copilot-sdk", "version")} (runtime ${manifestField("@github/copilot-sdk", "copilotCliVersion")})`;

test(`${runtime} with config discovery attributes each line to its author`, async () => {
  const result = await runScenario(copilotScript, copilotDriver(true));
  assert.deepEqual(result.blame, expectedBlame({ agent: "copilot", model: copilotModel, session: result.session }));
});

// The SDK leaves enableConfigDiscovery off by default, and then the runtime
// loads no hook files, so an application built on the SDK records nothing
// unless it opts in. This pins that behavior: if a release starts running
// installed hooks by default, this test fails and the docs need updating.
test(`${runtime} with default options runs no installed hooks`, async () => {
  const result = await runScenario(copilotScript, copilotDriver(false));
  assert.deepEqual(result.blame, expectedWithoutHooks());
});
