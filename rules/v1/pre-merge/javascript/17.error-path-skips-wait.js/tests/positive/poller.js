export async function poll(url) {
  while (true) { // expect-finding
    try {
      const res = await fetch(url);
      await handle(res);
      await sleep(5000);
    } catch (err) {
      continue;
    }
  }
}

async function handle(res) {}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}
