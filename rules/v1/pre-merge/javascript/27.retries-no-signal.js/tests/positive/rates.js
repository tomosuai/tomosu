import pRetry from "p-retry";

export async function rates(url) {
  return pRetry(() => fetch(url, { signal: AbortSignal.timeout(5000) }), { retries: 5 }); // expect-finding
}
