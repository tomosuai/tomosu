import axios from "axios";

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

export async function waitForQuote(sku) {
  const deadline = Date.now() + 30_000;
  while (true) {
    try {
      return await axios.get(`https://pricing.internal/${sku}`, { timeout: 1000 });
    } catch (err) {
      if (Date.now() > deadline) throw err;
      console.warn("pricing unavailable, retrying");
      await sleep(1000);
    }
  }
}

export async function pollQueue(queue) {
  while (true) {
    const job = await queue.take();
    await handle(job);
  }
}
