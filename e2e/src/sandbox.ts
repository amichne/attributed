// A throwaway user and repository for one agent run. Every location an agent
// or Git reads from the user (home, XDG dirs, CODEX_HOME, COPILOT_HOME, global
// Git config) points inside the sandbox, and child processes get an
// environment built from an allowlist, so no credential, config, or hook on
// the machine running the tests is visible to them.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

import type { CommandOutput } from "./contracts.ts";
import type { EgressGuard } from "./egress.ts";

/** An absolute path to an executable git-attributed binary. */
export type AttributedBinary = string & { readonly __brand: "AttributedBinary" };

/** Reads ATTRIBUTED_BIN, the binary under test. */
export function attributedBinaryFromEnv(): AttributedBinary {
  const value = process.env["ATTRIBUTED_BIN"];
  if (value === undefined || value === "") {
    throw new Error("MISSING_ENV: set ATTRIBUTED_BIN to a built git-attributed binary (go build -o <path> ./cmd/git-attributed)");
  }
  const resolved = path.resolve(value);
  try {
    fs.accessSync(resolved, fs.constants.X_OK);
  } catch {
    throw new Error(`MISSING_BINARY: ATTRIBUTED_BIN is not an executable file: ${resolved}`);
  }
  return resolved as AttributedBinary;
}

/** The environment every process in the sandbox runs with. */
export type ChildEnv = Readonly<Record<string, string>>;

/** The commit author of every human edit; blame names human lines by the email's local part. */
export const human = { name: "Ada Lovelace", email: "ada@example.invalid", identity: "ada" } as const;

type NotAttributed<Args extends readonly string[]> = Args extends readonly ["attributed", ...(readonly string[])] ? never : unknown;

export type Sandbox = {
  readonly root: string;
  readonly home: string;
  readonly repo: string;
  readonly codexHome: string;
  readonly copilotHome: string;
  readonly env: ChildEnv;
  /** Runs git in the repository and returns stdout. The binary under test has its own typed entry, `attributed`. */
  readonly git: <const Args extends readonly string[]>(args: Args & NotAttributed<Args>) => string;
  /** Runs `git attributed <command> --json` in the repository and returns what it prints. */
  readonly attributed: <Command extends keyof CommandOutput>(command: Command, ...args: readonly string[]) => CommandOutput[Command];
  readonly write: (file: string, text: string) => void;
  readonly read: (file: string) => string;
  /**
   * Replaces the installed binary with a file the kernel cannot execute, as
   * an interrupted download or a wrong build does. Returns the repair.
   */
  readonly damageBinary: () => () => void;
  readonly remove: () => void;
};

export function createSandbox(binary: AttributedBinary, egress: EgressGuard): Sandbox {
  // Resolve symlinks once (macOS tmp is /var -> /private/var) so every path
  // the agents report matches the paths the test writes.
  const root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), "attributed-e2e-")));
  const home = path.join(root, "home");
  const repo = path.join(root, "repo");
  const bin = path.join(root, "bin");
  const tmp = path.join(root, "tmp");
  const codexHome = path.join(home, ".codex");
  const copilotHome = path.join(home, ".copilot");
  for (const dir of [home, repo, bin, tmp, path.join(home, ".config", "git")]) fs.mkdirSync(dir, { recursive: true });
  fs.writeFileSync(path.join(home, ".config", "git", "config"), "");
  // Users run `git attributed`, which Git finds on PATH.
  const installed = path.join(bin, "git-attributed");
  fs.symlinkSync(binary, installed);

  const env = childEnv({ home, bin, tmp, codexHome, copilotHome, proxy: egress.proxyUrl });
  const run = (command: string, args: readonly string[]): string =>
    execFileSync(command, args, { cwd: repo, env, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });

  run("git", ["init", "-q", "-b", "main"]);
  for (const [key, value] of [
    ["user.name", human.name],
    ["user.email", human.email],
    ["core.autocrlf", "false"],
    ["commit.gpgsign", "false"],
  ] as const) {
    run("git", ["config", key, value]);
  }
  // The product's own install path: hooks for every agent in the user's
  // home, and Git hooks in this repository.
  run("git", ["attributed", "setup"]);

  return {
    root,
    home,
    repo,
    codexHome,
    copilotHome,
    env,
    git: (args) => run("git", args),
    // The Go types that write this output generate CommandOutput, and the binary under test comes from the same commit.
    attributed: <Command extends keyof CommandOutput>(command: Command, ...args: readonly string[]) =>
      JSON.parse(run("git", ["attributed", command, "--json", ...args])) as CommandOutput[Command],
    write: (file, text) => fs.writeFileSync(path.join(repo, file), text),
    read: (file) => fs.readFileSync(path.join(repo, file), "utf8"),
    damageBinary: () => {
      fs.unlinkSync(installed);
      // A shell runs such a file as a script and exits 2 on its first line.
      fs.writeFileSync(installed, "damaged )\n", { mode: 0o755 });
      return () => {
        fs.unlinkSync(installed);
        fs.symlinkSync(binary, installed);
      };
    },
    remove: () => fs.rmSync(root, { recursive: true, force: true }),
  };
}

/** Commits every change as the human, at a fixed time. */
export function commitAll(sandbox: Sandbox, message: string): void {
  sandbox.git(["add", "-A"]);
  sandbox.git(["commit", "-q", "-m", message]);
}

function childEnv(dirs: {
  readonly home: string;
  readonly bin: string;
  readonly tmp: string;
  readonly codexHome: string;
  readonly copilotHome: string;
  readonly proxy: string;
}): ChildEnv {
  const inheritedPath = process.env["PATH"];
  if (inheritedPath === undefined || inheritedPath === "") throw new Error("MISSING_ENV: PATH is empty; git and node must be on PATH");
  const fixedDate = "2026-01-01T00:00:00Z";
  return {
    PATH: [dirs.bin, inheritedPath].join(path.delimiter),
    HOME: dirs.home,
    XDG_CONFIG_HOME: path.join(dirs.home, ".config"),
    XDG_STATE_HOME: path.join(dirs.home, ".local", "state"),
    XDG_CACHE_HOME: path.join(dirs.home, ".cache"),
    XDG_DATA_HOME: path.join(dirs.home, ".local", "share"),
    TMPDIR: dirs.tmp,
    CODEX_HOME: dirs.codexHome,
    COPILOT_HOME: dirs.copilotHome,
    // Copilot skips GitHub authentication, telemetry, and updates, and
    // accepts only a local provider.
    COPILOT_OFFLINE: "true",
    COPILOT_AUTO_UPDATE: "false",
    GIT_CONFIG_NOSYSTEM: "1",
    GIT_AUTHOR_DATE: fixedDate,
    GIT_COMMITTER_DATE: fixedDate,
    GIT_TERMINAL_PROMPT: "0",
    HTTP_PROXY: dirs.proxy,
    HTTPS_PROXY: dirs.proxy,
    ALL_PROXY: dirs.proxy,
    http_proxy: dirs.proxy,
    https_proxy: dirs.proxy,
    all_proxy: dirs.proxy,
    NO_PROXY: "127.0.0.1,localhost",
    no_proxy: "127.0.0.1,localhost",
  };
}
