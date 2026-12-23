// One scenario run: an egress guard, the canned model, and a sandbox with
// Ada's baseline commit, torn down afterwards. The Driver runs the agent's
// two turns; Ada's edit between them and the final commit happen here, so
// every agent runs the same steps.
import assert from "node:assert/strict";

import { type BlamedLine, blame, verifyIssues } from "./attribution.ts";
import { type EgressGuard, startEgressGuard } from "./egress.ts";
import { type CannedModel, type TurnScript, promptFor, startCannedModel } from "./model-server.ts";
import { type Sandbox, attributedBinaryFromEnv, commitAll, createSandbox } from "./sandbox.ts";
import { type ScenarioFile, baseline, firstTurn, humanEditBetweenTurns, secondTurn } from "./scenario.ts";

export type Turns = {
  /** Runs one agent turn whose prompt carries the marker, and resolves when it ends. */
  readonly run: (prompt: string) => Promise<void>;
};

export type Driver = {
  /** Prepares the agent (provider, trust) and returns the turn runner plus the session ID to expect. */
  readonly start: (context: { readonly sandbox: Sandbox; readonly model: CannedModel }) => Promise<Turns & { readonly session: () => string }>;
  readonly stop: () => Promise<void>;
};

export type ScenarioResult = {
  readonly session: string;
  readonly blame: Readonly<Record<ScenarioFile, readonly BlamedLine[]>>;
};

/** Builds the agent's script; file tools that need absolute paths read them from the sandbox. */
export type ScriptFor = (sandbox: Sandbox) => readonly TurnScript[];

/** The state of the installed binary while the agent works; Ada's commits always find it working. */
export type BinaryDuringTurns = "working" | "damaged";

function enterTurns(sandbox: Sandbox, state: BinaryDuringTurns): () => void {
  switch (state) {
    case "working":
      return () => undefined;
    case "damaged":
      return sandbox.damageBinary();
  }
}

export async function runScenario(scriptFor: ScriptFor, driver: Driver, binaryDuringTurns: BinaryDuringTurns = "working"): Promise<ScenarioResult> {
  const binary = attributedBinaryFromEnv();
  const egress: EgressGuard = await startEgressGuard();
  const sandbox = createSandbox(binary, egress);
  const script = scriptFor(sandbox);
  const model = await startCannedModel(script);
  try {
    sandbox.write("calc.py", baseline);
    commitAll(sandbox, "baseline");

    const turns = await driver.start({ sandbox, model });
    const leaveTurns = enterTurns(sandbox, binaryDuringTurns);
    await turns.run(promptFor(firstTurn, "Add mul() to calc.py and create ops.py."));
    sandbox.write("calc.py", humanEditBetweenTurns(sandbox.read("calc.py")));
    await turns.run(promptFor(secondTurn, "Tag sub() and write shell.txt."));
    const session = turns.session();
    await driver.stop();
    leaveTurns();

    commitAll(sandbox, "agent work");

    assert.deepEqual(model.violations(), [], "the canned model received requests its script does not cover");
    const expectedRequests = script.reduce((sum, turn) => sum + turn.replies.length, 0);
    assert.equal(model.served().length, expectedRequests, `expected one model request per scripted reply: ${JSON.stringify(model.served())}`);
    assert.deepEqual(egress.attempts(), [], "an agent tried to reach a remote host");
    assert.deepEqual(verifyIssues(sandbox), [], "git attributed verify --deep reported issues");

    return {
      session,
      blame: { "calc.py": blame(sandbox, "calc.py"), "ops.py": blame(sandbox, "ops.py"), "shell.txt": blame(sandbox, "shell.txt") },
    };
  } finally {
    await driver.stop().catch(() => undefined);
    await model.close();
    await egress.close();
    if (process.env["E2E_KEEP_SANDBOX"] === "1") {
      process.stderr.write(`kept sandbox ${sandbox.root}\n`);
    } else {
      sandbox.remove();
    }
  }
}
