// The installed agent packages, read from e2e/node_modules, which `npm ci`
// lays out from the lockfile.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import { record } from "./json.ts";

const modules = path.join(path.dirname(path.dirname(fileURLToPath(import.meta.url))), "node_modules");

export type Manifest = { readonly file: string; readonly fields: Readonly<Record<string, unknown>> };

export function manifest(pkg: string): Manifest {
  const file = path.join(modules, pkg, "package.json");
  let parsed: unknown;
  try {
    parsed = JSON.parse(fs.readFileSync(file, "utf8"));
  } catch {
    throw new Error(`MISSING_DEPENDENCY: ${pkg} is not installed; run npm ci --ignore-scripts in e2e/`);
  }
  return { file, fields: record(parsed, file) };
}

/** A string field of an installed package's manifest, such as version. */
export function manifestField(pkg: string, field: string): string {
  const value = manifest(pkg).fields[field];
  if (typeof value !== "string") throw new Error(`${pkg}/package.json has no string ${field}`);
  return value;
}
