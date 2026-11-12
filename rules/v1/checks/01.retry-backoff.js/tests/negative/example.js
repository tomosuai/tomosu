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
