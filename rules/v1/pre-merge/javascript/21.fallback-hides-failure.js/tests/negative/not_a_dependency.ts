import { ObjectId } from "mongodb";
import { log } from "./log";

// Parsing an id and reading the incoming request are not calls to a dependency.
export function toId(raw: string): ObjectId | null {
  try {
    return new ObjectId(raw);
  } catch {
    return null;
  }
}

export async function bodyOf(request: Request): Promise<unknown> {
  try {
    return await request.clone().json();
  } catch {
    return undefined;
  }
}

// The failure is logged with a bare log() helper.
export async function shareFor(id: string) {
  try {
    const res = await fetch(`https://share.internal/${id}`, { signal: AbortSignal.timeout(2000) });
    return await res.json();
  } catch (e) {
    log(e);
    return null;
  }
}

// The error goes back to the caller as the answer (a tool reply for a model).
export async function searchTool(q: string): Promise<string> {
  try {
    const res = await fetch(`https://search.internal/?q=${encodeURIComponent(q)}`, { signal: AbortSignal.timeout(5000) });
    return await res.text();
  } catch (error) {
    return `search failed: ${error}`;
  }
}
