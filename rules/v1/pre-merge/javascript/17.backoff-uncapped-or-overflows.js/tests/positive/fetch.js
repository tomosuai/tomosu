export async function fetchWithRetry(url) {
  for (let attempt = 0; ; attempt++) {
    try {
      return await fetch(url);
    } catch (err) {
      await new Promise((resolve) => setTimeout(resolve, 2 ** attempt * 100)); // expect-finding
    }
  }
}
