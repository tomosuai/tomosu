// Waits between attempts with the usual promise-wrapped setTimeout.
export async function send(endpoint, body) {
  for (let attempt = 0; attempt < 3; attempt++) {
    try {
      const res = await fetch(endpoint, { method: "POST", body, signal: AbortSignal.timeout(3000) });
      if (res.ok) return true;
    } catch {
      console.warn("send failed", attempt);
    }
    await new Promise((resolve) => setTimeout(resolve, 500 * 2 ** attempt));
  }
  return false;
}
