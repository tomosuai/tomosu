// allow-finding: 01.external-call-timeouts.js (this example is clean for its own rule; the code also has this other problem)
export async function fetchWithRetry(url) {
  for (let attempt = 0; attempt < 12; attempt++) {
    try {
      return await fetch(url);
    } catch (err) {
      await new Promise((resolve) => setTimeout(resolve, Math.min(30000, 2 ** attempt * 100) * Math.random()));
    }
  }
  throw new Error("gave up");
}
