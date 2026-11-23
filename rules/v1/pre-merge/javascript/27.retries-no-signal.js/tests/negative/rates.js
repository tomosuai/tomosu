import pRetry from "p-retry";

export async function rates(url, log) {
  return pRetry(() => fetch(url, { signal: AbortSignal.timeout(5000) }), {
    retries: 5,
    onFailedAttempt: (error) => log.warn({ attempt: error.attemptNumber, err: error.message }, "retrying rates"),
  });
}
