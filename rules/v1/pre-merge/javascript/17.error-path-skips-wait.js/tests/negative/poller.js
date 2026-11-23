// allow-finding: 01.external-call-timeouts.js (this example is clean for its own rule; the code also has this other problem)
export async function poll(url) {
  while (true) {
    try {
      const res = await fetch(url);
      await handle(res);
      await sleep(5000);
    } catch (err) {
      await sleep(5000);
      continue;
    }
  }
}

async function handle(res) {}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}
