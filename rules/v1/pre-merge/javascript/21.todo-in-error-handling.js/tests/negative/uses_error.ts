// The error reaches the caller in the result; the TODO is about its shape.
export async function runTool(input: string): Promise<{ ok: boolean; error?: unknown }> {
  try {
    await fetch("https://tools.internal/run", { method: "POST", body: input, signal: AbortSignal.timeout(5000) });
    return { ok: true };
  } catch (error) {
    // TODO: a typed error part for the next major version
    return { ok: false, error };
  }
}
