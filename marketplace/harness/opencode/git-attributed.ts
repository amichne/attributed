// git-attributed-hook: opencode-plugin
// Projected from Attributed's integrations/ source - do not edit the installed copy.
// Scope: OpenCode fires these hooks for local tool executions only. MCP tool calls,
// some subagent paths, and failed tool calls have no dedicated plugin hook.
// OpenCode tool hooks do not expose the model, so the plugin records each session's
// model from chat.message and chat.params and adds it to the payload as model.

interface OpenCodeHookRule {
  id: string;
  event: 'tool.execute.before' | 'tool.execute.after';
  matcher?: string;
  command: string[];
  cwd?: string;
  timeoutMs?: number;
}

const HOOK_RULES: readonly OpenCodeHookRule[] = [
  {"id":"opencode-pre-edit","event":"tool.execute.before","matcher":"^(edit|write|apply_patch)$","command":["git-attributed","checkpoint","portable-opencode","--type","human","--hook-input","stdin"],"timeoutMs":30000},
  {"id":"opencode-post-edit","event":"tool.execute.after","matcher":"^(edit|write|apply_patch)$","command":["git-attributed","checkpoint","portable-opencode","--type","ai","--hook-input","stdin"],"timeoutMs":30000},
  {"id":"opencode-shell-pre","event":"tool.execute.before","matcher":"^bash$","command":["git-attributed","checkpoint","portable-opencode","--type","human","--hook-input","stdin"],"timeoutMs":30000},
  {"id":"opencode-shell-post","event":"tool.execute.after","matcher":"^bash$","command":["git-attributed","checkpoint","portable-opencode","--type","ai","--hook-input","stdin"],"timeoutMs":30000}
];

const PAYLOAD_LIMIT_BYTES = 32768;
const DEFAULT_TIMEOUT_MS = 30000;
const KILL_GRACE_MS = 1000;
const MAX_TRACKED_SESSIONS = 256;
const MAX_MODEL_BYTES = 256;

interface OpenCodePluginContext {
  directory: string;
  worktree?: string;
}

interface OpenCodeToolInput {
  tool?: string;
  sessionID?: string;
  callID?: string;
  args?: unknown;
}

interface OpenCodeToolOutput {
  args?: unknown;
}

// The model fields of OpenCode's chat.message and chat.params hook input.
interface OpenCodeChatMessageInput {
  sessionID?: string;
  model?: { modelID?: unknown };
}

interface OpenCodeChatParamsInput {
  sessionID?: string;
  model?: { id?: unknown };
}

interface OpenCodeToolResult {
  title?: unknown;
  output?: unknown;
  metadata?: unknown;
}

interface OpenCodeCompiledRule {
  rule: OpenCodeHookRule;
  matcher: RegExp | null;
}

function safeStringify(value: unknown): string {
  try {
    return JSON.stringify(value);
  } catch {
    return '{}';
  }
}

function payloadByteLength(value: string): number {
  return new TextEncoder().encode(value).byteLength;
}

// git-attributed: preserve bounded file paths
const MAX_PATH_ARGUMENT_BYTES = 2048;
const MAX_PATH_LIST_ENTRIES = 100;
const PATH_KEYS = ['filePath', 'file_path', 'file', 'path'];
const PATH_LIST_KEYS = [
  'filePaths', 'file_paths', 'editedFilepaths', 'edited_filepaths', 'files'
];
const PATCH_PATH_PATTERN = /^\*\*\* (?:Add File|Update File|Delete File|Move to): (.+)$/gm;

interface PathBudget {
  remaining: number;
}

function parseArguments(value: unknown): Record<string, unknown> {
  let args = value;
  if (typeof args === 'string') {
    try {
      args = JSON.parse(args);
    } catch {
      return {};
    }
  }
  if (args === null || typeof args !== 'object' || Array.isArray(args)) return {};
  return args as Record<string, unknown>;
}

function takePath(path: unknown, budget: PathBudget): path is string {
  if (typeof path !== 'string') return false;
  const size = payloadByteLength(path);
  if (size > budget.remaining) return false;
  budget.remaining -= size;
  return true;
}

function takePaths(paths: unknown, budget: PathBudget): string[] {
  if (!Array.isArray(paths)) return [];
  const kept: string[] = [];
  for (const path of paths.slice(0, MAX_PATH_LIST_ENTRIES)) {
    if (takePath(path, budget)) kept.push(path);
  }
  return kept;
}

function patchTextPaths(patchText: unknown): string[] {
  if (typeof patchText !== 'string') return [];
  return Array.from(patchText.matchAll(PATCH_PATH_PATTERN), (match) => match[1].trim());
}

function safePathArguments(value: unknown): Record<string, unknown> {
  const input = parseArguments(value);
  const budget: PathBudget = { remaining: MAX_PATH_ARGUMENT_BYTES };
  const safe: Record<string, unknown> = {};
  for (const key of PATH_KEYS) {
    if (takePath(input[key], budget)) safe[key] = input[key];
  }
  for (const key of PATH_LIST_KEYS) {
    const kept = takePaths(input[key], budget);
    if (kept.length > 0) safe[key] = kept;
  }
  const patched = takePaths(patchTextPaths(input.patchText), budget);
  if (patched.length > 0) {
    safe.files = [...(Array.isArray(safe.files) ? safe.files : []), ...patched];
  }
  return safe;
}

// Keep the payload bounded: reduce oversized tool arguments to their file
// paths first, then drop the result object, so the command always receives
// parseable JSON.
function boundedPayload(payload: Record<string, unknown>): string {
  const full = safeStringify(payload);
  if (payloadByteLength(full) <= PAYLOAD_LIMIT_BYTES) return full;
  const withoutArgs = { ...payload, args: safePathArguments(payload.args) };
  const trimmed = safeStringify(withoutArgs);
  if (payloadByteLength(trimmed) <= PAYLOAD_LIMIT_BYTES) return trimmed;
  const withoutResult = safeStringify({ ...withoutArgs, result: '[truncated]' });
  if (payloadByteLength(withoutResult) <= PAYLOAD_LIMIT_BYTES) return withoutResult;
  const minimal: Record<string, unknown> = {
    target: 'opencode',
    hook: payload.hook,
    event: payload.event,
    tool: payload.tool,
    args: {},
    timestamp: payload.timestamp
  };
  for (const key of ['sessionID', 'callID', 'model']) {
    const value = payload[key];
    if (typeof value === 'string' && payloadByteLength(value) <= 1024) {
      minimal[key] = value;
    }
  }
  return safeStringify(minimal);
}

// Session models, newest last, so the map stays bounded in a long-lived server.
class SessionModels {
  private readonly models = new Map<string, string>();

  record(sessionID: unknown, model: unknown): void {
    if (typeof sessionID !== 'string' || sessionID === '') return;
    if (typeof model !== 'string' || model === '') return;
    if (payloadByteLength(model) > MAX_MODEL_BYTES) return;
    this.models.delete(sessionID);
    this.models.set(sessionID, model);
    if (this.models.size > MAX_TRACKED_SESSIONS) {
      const oldest = this.models.keys().next().value;
      if (oldest !== undefined) this.models.delete(oldest);
    }
  }

  get(sessionID: unknown): string | undefined {
    return typeof sessionID === 'string' ? this.models.get(sessionID) : undefined;
  }
}

function buildPayload(
  rule: OpenCodeHookRule,
  input: OpenCodeToolInput,
  args: unknown,
  model: string | undefined,
  result?: unknown
): Record<string, unknown> {
  const payload: Record<string, unknown> = {
    target: 'opencode',
    hook: rule.id,
    event: rule.event === 'tool.execute.before' ? 'pre-tool-use' : 'post-tool-use',
    tool: input.tool,
    args,
    sessionID: input.sessionID,
    callID: input.callID,
    timestamp: new Date().toISOString()
  };
  if (model !== undefined) payload.model = model;
  if (result !== undefined) payload.result = result;
  return payload;
}

// Hooks finish before OpenCode continues, so the pre-edit snapshot exists before
// the tool writes and the post-edit snapshot exists before the next tool starts.
// Failures are logged, and every process gets a bounded lifetime so a broken
// hook cannot disrupt the session. Without git-attributed on PATH, a rule
// records nothing and stays silent.
async function runRule(
  rule: OpenCodeHookRule,
  projectRoot: string,
  payload: string
): Promise<void> {
  if (Bun.which(rule.command[0]) === null) return;
  try {
    const cwd = rule.cwd ? projectRoot + '/' + rule.cwd : projectRoot;
    const proc = Bun.spawn({
      cmd: rule.command,
      cwd,
      stdin: 'pipe',
      stdout: 'inherit',
      stderr: 'inherit'
    });
    const timeoutMs = rule.timeoutMs ?? DEFAULT_TIMEOUT_MS;
    let graceTimer: ReturnType<typeof setTimeout> | undefined;
    const timer = setTimeout(() => {
      proc.kill('SIGTERM');
      graceTimer = setTimeout(() => proc.kill('SIGKILL'), KILL_GRACE_MS);
    }, timeoutMs);
    try {
      proc.stdin.write(payload);
      proc.stdin.end();
      const exitCode = await proc.exited;
      if (exitCode !== 0) {
        console.error(
          '[git-attributed] opencode hook "' + rule.id + '" exited with code ' + exitCode
        );
      }
    } finally {
      clearTimeout(timer);
      if (graceTimer !== undefined) clearTimeout(graceTimer);
    }
  } catch (error: unknown) {
    console.error('[git-attributed] opencode hook "' + rule.id + '" failed:', error);
  }
}

export const GitAttributedHooks = (context: OpenCodePluginContext) => {
  const projectRoot = context.worktree || context.directory;
  const sessionModels = new SessionModels();
  const compiled: OpenCodeCompiledRule[] = [];
  for (const rule of HOOK_RULES) {
    if (rule.matcher === undefined) {
      compiled.push({ rule, matcher: null });
      continue;
    }
    try {
      compiled.push({ rule, matcher: new RegExp(rule.matcher) });
    } catch (error: unknown) {
      console.error(
        '[git-attributed] opencode hook "' + rule.id + '" has an invalid matcher:',
        rule.matcher
      );
    }
  }

  return Promise.resolve({
    // The model the user picked for the message; chat.params then names the
    // model each request actually uses, which can differ for subagents.
    'chat.message': async (input: OpenCodeChatMessageInput) => {
      sessionModels.record(input.sessionID, input.model?.modelID);
    },
    'chat.params': async (input: OpenCodeChatParamsInput) => {
      sessionModels.record(input.sessionID, input.model?.id);
    },
    'tool.execute.before': async (input: OpenCodeToolInput, output: OpenCodeToolOutput) => {
      const running: Promise<void>[] = [];
      for (const entry of compiled) {
        if (entry.rule.event !== 'tool.execute.before') continue;
        if (entry.matcher !== null && !entry.matcher.test(String(input.tool))) continue;
        running.push(runRule(
          entry.rule,
          projectRoot,
          boundedPayload(buildPayload(
            entry.rule, input, output.args, sessionModels.get(input.sessionID)
          ))
        ));
      }
      await Promise.all(running);
    },
    'tool.execute.after': async (input: OpenCodeToolInput, output: OpenCodeToolResult) => {
      const running: Promise<void>[] = [];
      for (const entry of compiled) {
        if (entry.rule.event !== 'tool.execute.after') continue;
        if (entry.matcher !== null && !entry.matcher.test(String(input.tool))) continue;
        const result = {
          title: output.title,
          output: output.output,
          metadata: output.metadata
        };
        running.push(runRule(
          entry.rule,
          projectRoot,
          boundedPayload(buildPayload(
            entry.rule, input, input.args, sessionModels.get(input.sessionID), result
          ))
        ));
      }
      await Promise.all(running);
    }
  });
};
