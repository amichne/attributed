// Reads what a user sees: `git attributed blame --json` per line, and
// `git attributed verify --deep`. Only the fields under test are kept;
// timestamps and per-session counters are dropped.
import { isRecord, oneOf } from "./json.ts";
import type { Sandbox } from "./sandbox.ts";

/** Who wrote a line, as blame reports it. */
export type LineAuthor =
  | { readonly author: "human"; readonly identity: string }
  | { readonly author: "ai"; readonly agent: string; readonly model: string; readonly session: string }
  | { readonly author: "human-override"; readonly identity: string; readonly agent: string; readonly model: string; readonly session: string }
  | { readonly author: "untracked" };

export type BlamedLine = { readonly number: number; readonly content: string } & LineAuthor;

export function blame(sandbox: Sandbox, file: string): readonly BlamedLine[] {
  const output: unknown = JSON.parse(sandbox.attributed(["blame", "--json", file]));
  if (!isRecord(output) || !Array.isArray(output["lines"])) throw new Error(`blame --json ${file}: no lines array`);
  return output["lines"].map((line: unknown, index) => parseLine(file, index, line));
}

/** Runs `verify --deep` and returns its issues; a clean repository returns none. */
export function verifyIssues(sandbox: Sandbox): readonly unknown[] {
  const output: unknown = JSON.parse(sandbox.attributed(["verify", "--deep", "--json"]));
  if (!isRecord(output) || !Array.isArray(output["issues"])) throw new Error("verify --json: no issues array");
  return output["issues"];
}

function parseLine(file: string, index: number, line: unknown): BlamedLine {
  const where = `blame ${file} line ${index + 1}`;
  if (!isRecord(line) || typeof line["number"] !== "number" || typeof line["content"] !== "string" || !isRecord(line["attribution"])) {
    throw new Error(`${where}: unexpected shape ${JSON.stringify(line)}`);
  }
  const position = { number: line["number"], content: line["content"] };
  const value = line["attribution"];
  const author = parseAuthor(value["author"], where);
  switch (author) {
    case "human":
      return { ...position, author, identity: text(value, "identity", where) };
    case "ai":
      return { ...position, author, agent: text(value, "agent", where), model: text(value, "model", where), session: text(value, "session", where) };
    case "human-override":
      return {
        ...position,
        author,
        identity: text(value, "identity", where),
        agent: text(value, "agent", where),
        model: text(value, "model", where),
        session: text(value, "session", where),
      };
    case "untracked":
      return { ...position, author };
  }
}

const authors = ["human", "ai", "human-override", "untracked"] as const satisfies readonly LineAuthor["author"][];

function parseAuthor(value: unknown, where: string): LineAuthor["author"] {
  return oneOf(authors, value, `${where} author`);
}

function text(value: Record<string, unknown>, key: string, where: string): string {
  const field = value[key];
  if (typeof field !== "string") throw new Error(`${where}: ${key} is not a string`);
  return field;
}
