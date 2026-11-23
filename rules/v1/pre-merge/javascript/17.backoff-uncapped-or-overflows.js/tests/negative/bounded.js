// allow-finding: 01.external-call-timeouts.js (this example is clean for its own rule; the code also has this other problem)
const MAX_ATTEMPTS = 3;

export async function fetchWithRetry(url) {
  for (let attempt = 0; attempt < MAX_ATTEMPTS; attempt++) {
    try {
      return await fetch(url);
    } catch (err) {
      await new Promise((resolve) => setTimeout(resolve, 2 ** attempt * 100));
    }
  }
  throw new Error("gave up");
}
