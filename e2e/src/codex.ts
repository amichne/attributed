// Codex, from the pinned @openai/codex package: provider configuration, the
// app-server JSON-RPC client, the hook trust step, and the scenario script in
// Codex's own tools (apply_patch and exec_command).
import { type ChildProcessWithoutNullStreams, spawn } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import readline from "node:readline";

import type { CannedReply, TurnScript } from "./model-server.ts";
import { arrayField, isRecord, oneOf, record, stringField } from "./json.ts";
import { manifest } from "./packages.ts";
import type { Sandbox } from "./sandbox.ts";
import { agentTaggedLine, firstTurn, insertedByAgent, opsFile, secondTurn, shellCommand } from "./scenario.ts";

/**
 * A slug from the model catalog bundled in the pinned Codex. Codex offers the
 * apply_patch tool only to catalog models, so a made-up name would leave the
 * scenario without its edit tool. The canned server answers for it all the same.
 */
export const codexModel = "gpt-5.5";

/** The Codex launcher script from the installed @openai/codex package. */
export function codexLauncher(): string {
  const { file, fields } = manifest("@openai/codex");
  const bin = fields["bin"];
  const entry = typeof bin === "string" ? bin : isRecord(bin) ? bin["codex"] : undefined;
  if (typeof entry !== "string") throw new Error("MISSING_DEPENDENCY: @openai/codex declares no codex bin");
  return path.join(path.dirname(file), entry);
}

/** Writes the user's config.toml: the canned server is the only model provider. */
export function configureCodexProvider(sandbox: Sandbox, baseUrl: string): void {
  fs.mkdirSync(sandbox.codexHome, { recursive: true });
  fs.writeFileSync(
    path.join(sandbox.codexHome, "config.toml"),
    [
      `model = "${codexModel}"`,
      `model_provider = "canned"`,
      ``,
      `[model_providers.canned]`,
      `name = "canned"`,
      `base_url = "${baseUrl}"`,
      `wire_api = "responses"`,
      `requires_openai_auth = false`,
      ``,
      // Two Codex features reach remote hosts and play no part in tool calls
      // or hooks: the plugin marketplace sync on startup (github.com,
      // api.github.com, chatgpt.com) and, in `codex exec`, analytics
      // (ab.chatgpt.com).
      `[analytics]`,
      `enabled = false`,
      ``,
      `[features]`,
      `plugins = false`,
      ``,
    ].join("\n"),
  );
}

type Pending = { readonly resolve: (value: unknown) => void; readonly reject: (error: Error) => void };
type Waiter = { readonly method: string; readonly accept: (params: unknown) => boolean; readonly resolve: (params: unknown) => void };

/** A `codex app-server` process spoken to over stdio JSON-RPC. */
export class AppServer {
  readonly #child: ChildProcessWithoutNullStreams;
  readonly #pending = new Map<number, Pending>();
  readonly #waiters: Waiter[] = [];
  readonly #unexpected: string[] = [];
  readonly #stderr: string[] = [];
  #nextId = 1;

  private constructor(child: ChildProcessWithoutNullStreams) {
    this.#child = child;
    readline.createInterface({ input: child.stdout }).on("line", (line) => this.#receive(line));
    child.stderr.on("data", (chunk: Buffer) => this.#stderr.push(chunk.toString("utf8")));
    child.on("exit", (code, signal) => {
      for (const pending of this.#pending.values()) pending.reject(new Error(`codex app-server exited (${code ?? signal}): ${this.#stderr.join("")}`));
      this.#pending.clear();
    });
  }

  static async start(sandbox: Sandbox): Promise<AppServer> {
    const child = spawn(process.execPath, [codexLauncher(), "app-server"], { cwd: sandbox.repo, env: sandbox.env, stdio: ["pipe", "pipe", "pipe"] });
    const server = new AppServer(child);
    await server.request("initialize", { clientInfo: { name: "attributed-e2e", title: null, version: "0" }, capabilities: null });
    server.#send({ method: "initialized", params: {} });
    return server;
  }

  /** Server requests the test did not expect, such as approval prompts. */
  unexpected(): readonly string[] {
    return [...this.#unexpected];
  }

  request(method: string, params: unknown): Promise<unknown> {
    const id = this.#nextId++;
    const result = new Promise<unknown>((resolve, reject) => this.#pending.set(id, { resolve, reject }));
    this.#send({ id, method, params });
    return withTimeout(result, `${method} response`);
  }

  /** Starts a thread in which Codex never asks for approval, and returns its ID. */
  async startThread(cwd: string, model: string): Promise<ThreadId> {
    const reply = record(await this.request("thread/start", { cwd, model, approvalPolicy: "never", sandbox: "danger-full-access" }), "thread/start");
    return stringField(record(reply["thread"], "thread/start thread"), "id", "thread/start thread") as ThreadId;
  }

  /** Runs one turn and resolves with how it ended. */
  async runTurn(threadId: ThreadId, prompt: string): Promise<TurnEnd> {
    const completed = this.notification("turn/completed", (params) => isRecord(params) && params["threadId"] === threadId);
    await this.request("turn/start", { threadId, input: [{ type: "text", text: prompt, text_elements: [] }] });
    const turn = record(record(await completed, "turn/completed")["turn"], "turn/completed turn");
    return { status: oneOf(turnStatuses, turn["status"], "turn/completed turn status"), error: turn["error"] };
  }

  /** Resolves with the params of the next notification that matches. */
  notification(method: string, accept: (params: unknown) => boolean): Promise<unknown> {
    return withTimeout(new Promise((resolve) => this.#waiters.push({ method, accept, resolve })), `${method} notification`);
  }

  async stop(): Promise<void> {
    const exited = new Promise<void>((resolve) => this.#child.once("exit", () => resolve()));
    this.#child.stdin.end();
    const timer = setTimeout(() => this.#child.kill("SIGKILL"), 10_000);
    await exited;
    clearTimeout(timer);
  }

  #send(message: Record<string, unknown>): void {
    this.#child.stdin.write(`${JSON.stringify(message)}\n`);
  }

  #receive(line: string): void {
    const message: unknown = JSON.parse(line);
    if (!isRecord(message)) return;
    const { id, method, params, result, error } = message;
    if (typeof id === "number" && method === undefined) {
      const pending = this.#pending.get(id);
      this.#pending.delete(id);
      if (error !== undefined) pending?.reject(new Error(`codex app-server error: ${JSON.stringify(error)}`));
      else pending?.resolve(result);
      return;
    }
    if (id !== undefined && typeof method === "string") {
      // The threads run with approval policy "never", so the server has no
      // reason to ask the client anything.
      this.#unexpected.push(method);
      this.#send({ id, error: { code: -32601, message: "attributed-e2e answers no server requests" } });
      return;
    }
    if (typeof method !== "string") return;
    for (const waiter of [...this.#waiters]) {
      if (waiter.method === method && waiter.accept(params)) {
        this.#waiters.splice(this.#waiters.indexOf(waiter), 1);
        waiter.resolve(params);
      }
    }
  }
}

/** A thread ID from thread/start; the session ID Attributed records for Codex. */
export type ThreadId = string & { readonly __brand: "ThreadId" };

const turnStatuses = ["completed", "interrupted", "failed", "inProgress"] as const;
export type TurnEnd = { readonly status: (typeof turnStatuses)[number]; readonly error: unknown };

/**
 * Trusts the hooks setup installed, as a user does in Codex's /hooks screen:
 * hooks/list, then config/batchWrite of each hook's current hash under
 * hooks.state. Codex runs no user hook until this is done.
 */
export async function trustInstalledHooks(server: AppServer, cwd: string): Promise<number> {
  const hooks = await listHooks(server, cwd);
  const ours = hooks.filter(isAttributedHook);
  if (ours.length === 0) throw new Error(`codex lists no git-attributed hooks for ${cwd}: ${JSON.stringify(hooks)}`);
  const state = Object.fromEntries(ours.map((hook) => [hook.key, { trusted_hash: hook.currentHash }]));
  await server.request("config/batchWrite", {
    edits: [{ keyPath: "hooks.state", value: state, mergeStrategy: "upsert" }],
    reloadUserConfig: true,
  });
  const untrusted = (await listHooks(server, cwd)).filter((hook) => ours.some((own) => own.key === hook.key) && hook.trustStatus !== "trusted");
  if (untrusted.length > 0) throw new Error(`codex still does not trust: ${JSON.stringify(untrusted)}`);
  return ours.length;
}

const hookTrustStatuses = ["managed", "untrusted", "trusted", "modified"] as const;
const hookHandlerTypes = ["command", "mcpTool", "prompt", "agent"] as const;

type ListedHook = {
  readonly key: string;
  readonly currentHash: string;
  readonly trustStatus: (typeof hookTrustStatuses)[number];
  readonly handler: { readonly type: "command"; readonly command: string } | { readonly type: Exclude<(typeof hookHandlerTypes)[number], "command"> };
};

function isAttributedHook(hook: ListedHook): boolean {
  switch (hook.handler.type) {
    case "command":
      return hook.handler.command.includes("git-attributed") && hook.handler.command.includes("checkpoint codex");
    case "mcpTool":
    case "prompt":
    case "agent":
      return false;
  }
}

async function listHooks(server: AppServer, cwd: string): Promise<readonly ListedHook[]> {
  const reply = record(await server.request("hooks/list", { cwds: [cwd] }), "hooks/list");
  return arrayField(reply, "data", "hooks/list").flatMap((entry) =>
    arrayField(record(entry, "hooks/list entry"), "hooks", "hooks/list entry").map((raw) => parseHook(record(raw, "hooks/list hook"))),
  );
}

function parseHook(hook: Record<string, unknown>): ListedHook {
  const where = "hooks/list hook";
  const type = oneOf(hookHandlerTypes, hook["handlerType"], `${where} handlerType`);
  return {
    key: stringField(hook, "key", where),
    currentHash: stringField(hook, "currentHash", where),
    trustStatus: oneOf(hookTrustStatuses, hook["trustStatus"], `${where} trustStatus`),
    handler: type === "command" ? { type, command: stringField(hook, "command", where) } : { type },
  };
}

/** Trusts the installed hooks through a short-lived app-server. */
export async function trustHooksForUser(sandbox: Sandbox): Promise<number> {
  const server = await AppServer.start(sandbox);
  try {
    return await trustInstalledHooks(server, sandbox.repo);
  } finally {
    await server.stop();
  }
}

const patch = (...lines: readonly string[]): CannedReply => ({
  kind: "freeform-tool",
  name: "apply_patch",
  input: ["*** Begin Patch", ...lines, "*** End Patch", ""].join("\n"),
});

/** The scenario in Codex's tools. */
export const codexScript = (): readonly TurnScript[] => [
  {
    marker: firstTurn,
    replies: [
      patch("*** Update File: calc.py", "@@", "     return a + b", ...insertedByAgent.map((line) => `+${line}`), " def sub(a, b):"),
      patch("*** Add File: ops.py", ...opsFile.map((line) => `+${line}`)),
      { kind: "message", text: "Added mul() and ops.py." },
    ],
  },
  {
    marker: secondTurn,
    replies: [
      patch("*** Update File: calc.py", "@@", " def sub(a, b):", "-    return a - b", `+${agentTaggedLine}`),
      { kind: "function-tool", name: "exec_command", args: { cmd: shellCommand } },
      { kind: "message", text: "Tagged sub() and wrote shell.txt." },
    ],
  },
];

export function withTimeout<T>(promise: Promise<T>, what: string, ms = 120_000): Promise<T> {
  let timer: NodeJS.Timeout | undefined;
  const timeout = new Promise<never>((_, reject) => {
    timer = setTimeout(() => reject(new Error(`timed out after ${ms} ms waiting for ${what}`)), ms);
  });
  return Promise.race([promise, timeout]).finally(() => clearTimeout(timer));
}
