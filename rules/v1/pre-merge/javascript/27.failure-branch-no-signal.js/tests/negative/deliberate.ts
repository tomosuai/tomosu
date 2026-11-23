import { readFile } from "node:fs/promises";

// Parsing untrusted text: a failure is an expected answer, not an outage.
export function parsePayload(text: string): unknown {
  let value: unknown = null;
  try {
    value = JSON.parse(text);
  } catch {}
  return value;
}

export function hostOf(raw: string): string | undefined {
  try {
    return new URL(raw).host;
  } catch {
    return undefined;
  }
}

// The author wrote down why this I/O failure is fine to ignore.
export async function cachedNodeId(path: string): Promise<string | undefined> {
  try {
    return (await readFile(path, "utf8")).trim();
  } catch {
    // first start: no id file yet, a new one is created below
  }
  return undefined;
}

// Probing for a file: "not there" is an answer, not a failure.
import { access, realpath } from "node:fs/promises";

export async function firstExisting(paths: string[]): Promise<string | undefined> {
  for (const p of paths) {
    try {
      await access(p);
      return p;
    } catch {}
  }
  return undefined;
}

export async function resolvedRoots(roots: string[]): Promise<string[]> {
  const out: string[] = [];
  for (const root of roots) {
    try {
      out.push(await realpath(root));
    } catch {
      continue;
    }
  }
  return out;
}
