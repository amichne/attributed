// Readers for JSON from agent processes. Each names where the value came from
// and fails with that name instead of letting a missing field through.

export function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export function record(value: unknown, where: string): Record<string, unknown> {
  if (!isRecord(value)) throw new Error(`${where}: expected a JSON object, got ${JSON.stringify(value)}`);
  return value;
}

export function stringField(value: Record<string, unknown>, key: string, where: string): string {
  const field = value[key];
  if (typeof field !== "string") throw new Error(`${where}: ${key} is not a string in ${JSON.stringify(value)}`);
  return field;
}

export function arrayField(value: Record<string, unknown>, key: string, where: string): readonly unknown[] {
  const field = value[key];
  if (!Array.isArray(field)) throw new Error(`${where}: ${key} is not an array in ${JSON.stringify(value)}`);
  return field;
}

/** The port a server listening on TCP is bound to. */
export function listeningPort(address: string | { readonly port: number } | null, what: string): number {
  if (address === null || typeof address === "string") throw new Error(`${what} is not listening on a TCP port`);
  return address.port;
}

/** Parses a string into one of a closed set of values. */
export function oneOf<const T extends string>(values: readonly T[], value: unknown, where: string): T {
  const found = values.find((known) => known === value);
  if (found === undefined) throw new Error(`${where}: ${JSON.stringify(value)} is not one of ${values.join(", ")}`);
  return found;
}
