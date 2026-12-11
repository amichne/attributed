// The one scenario every agent runs, and the line attribution it must produce.
//
// 1. Ada commits calc.py (5 lines).
// 2. Turn 1, agent: inserts mul() into calc.py and creates ops.py.
// 3. Ada, between turns: tags the agent's `return a * b` line and appends div().
// 4. Turn 2, agent: tags sub()'s return line, then a shell command writes shell.txt.
// 5. Ada commits everything.
//
// The expected table below is derived from those steps alone. Each agent's
// script expresses the same edits in that agent's own tools.
import { human } from "./sandbox.ts";
import type { BlamedLine } from "./attribution.ts";
import { turnMarker } from "./model-server.ts";

export const firstTurn = turnMarker("first");
export const secondTurn = turnMarker("second");

export const baseline = [
  "# calc: small arithmetic helpers",
  "def add(a, b):",
  "    return a + b",
  "def sub(a, b):",
  "    return a - b",
].join("\n") + "\n";

/** Turn 1 inserts these after `    return a + b`. */
export const insertedByAgent = ["def mul(a, b):", "    return a * b"] as const;

export const opsFile = ["from calc import add, mul", "TOTAL = mul(add(1, 2), 3)"] as const;

/** Turn 2 rewrites sub()'s return line to this. */
export const agentTaggedLine = "    return a - b  # agent-checked";

/** Ada's edit between turns: tag the agent's line, append div(). */
export function humanEditBetweenTurns(calc: string): string {
  const tagged = calc.replace("    return a * b\n", "    return a * b  # reviewed\n");
  if (tagged === calc) throw new Error("calc.py does not hold the agent's mul() body after turn 1");
  return `${tagged}def div(a, b):\n    return a / b\n`;
}

export const shellCommand = "printf 'shell one\\nshell two\\n' > shell.txt";

/** The agent, model, and session the agent's lines must carry. */
export type AgentRun = { readonly agent: string; readonly model: string; readonly session: string };

export type ScenarioFile = "calc.py" | "ops.py" | "shell.txt";

type Expected = Readonly<Record<ScenarioFile, readonly BlamedLine[]>>;

export function expectedBlame(run: AgentRun): Expected {
  const ai = { author: "ai", ...run } as const;
  const ada = { author: "human", identity: human.identity } as const;
  const override = { author: "human-override", identity: human.identity, ...run } as const;
  return {
    "calc.py": [
      { number: 1, content: "# calc: small arithmetic helpers", ...ada },
      { number: 2, content: "def add(a, b):", ...ada },
      { number: 3, content: "    return a + b", ...ada },
      { number: 4, content: "def mul(a, b):", ...ai },
      { number: 5, content: "    return a * b  # reviewed", ...override },
      { number: 6, content: "def sub(a, b):", ...ada },
      { number: 7, content: agentTaggedLine, ...ai },
      { number: 8, content: "def div(a, b):", ...ada },
      { number: 9, content: "    return a / b", ...ada },
    ],
    "ops.py": opsFile.map((content, index) => ({ number: index + 1, content, ...ai })),
    "shell.txt": [
      { number: 1, content: "shell one", ...ai },
      { number: 2, content: "shell two", ...ai },
    ],
  };
}

/** The same files when no agent hook ran: every line is the committer's. */
export function expectedWithoutHooks(): Expected {
  const lines = (contents: readonly string[]): readonly BlamedLine[] =>
    contents.map((content, index) => ({ number: index + 1, content, author: "human", identity: human.identity }));
  const all = expectedBlame({ agent: "-", model: "-", session: "-" });
  return {
    "calc.py": lines(all["calc.py"].map((line) => line.content)),
    "ops.py": lines(opsFile),
    "shell.txt": lines(["shell one", "shell two"]),
  };
}
