export async function charge(url, payload) {
  for (let attempt = 0; attempt < 3; attempt++) { // expect-finding
    const res = await fetch(url, {
      method: "POST",
      body: JSON.stringify(payload),
      headers: { "Idempotency-Key": crypto.randomUUID() },
      signal: AbortSignal.timeout(10000),
    });
    if (res.ok) return res;
    await new Promise((r) => setTimeout(r, 1000 * 2 ** attempt));
  }
}
