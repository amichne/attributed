// What a user sees of the attribution, without the timestamps, which vary
// between runs. The Go types that write the JSON own the shapes in
// contracts.ts, so `npm run typecheck` rejects a reader that disagrees.
import type { Attribution, BlameLine, VerifyIssue } from "./contracts.ts";
import type { Sandbox } from "./sandbox.ts";

export type BlamedLine = Omit<BlameLine, "attribution"> & Omit<Attribution, "ts">;

export function blame(sandbox: Sandbox, file: string): readonly BlamedLine[] {
  return sandbox.attributed("blame", file).lines.map(({ attribution: { ts: _, ...author }, ...line }) => ({ ...line, ...author }));
}

/** Runs `verify --deep` and returns its issues; a clean repository returns none. */
export function verifyIssues(sandbox: Sandbox): readonly VerifyIssue[] {
  return sandbox.attributed("verify", "--deep").issues;
}
