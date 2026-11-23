// allow-finding: 22.retrying-permanent-errors.js (this example is clean for its own rule; the code also has this other problem)
// allow-finding: 22.retry-repeats-one-time-action.js (this example is clean for its own rule; the code also has this other problem)
import axios from "axios";

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

export async function charge(order) {
  for (let attempt = 0; attempt < 4; attempt++) {
    try {
      return await axios.post("https://payments.internal/charge", order, { timeout: 2000 });
    } catch (err) {
      console.warn("payment attempt failed", attempt);
      await sleep(Math.min(2 ** attempt * 100, 30_000) * Math.random());
    }
  }
  throw new Error("payment failed");
}

export async function chargeOnce(order) {
  try {
    return await axios.post("https://payments.internal/charge", order, { timeout: 2000 });
  } catch (err) {
    console.error("payment failed", err);
    throw err;
  }
}

// A pass over a collection is not a retry: each iteration fetches a
// different thing, so there is nothing to back off from.
export async function fetchAll(paths) {
  const out = [];
  for (const path of paths) {
    try {
      out.push(await axios.get(path, { timeout: 1000 }));
    } catch (err) {
      console.warn("skipping", path, err);
    }
  }
  return out;
}
