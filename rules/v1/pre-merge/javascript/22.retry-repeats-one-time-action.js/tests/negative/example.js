// allow-finding: 22.retrying-permanent-errors.js (this example is clean for its own rule; the code also has this other problem)
// allow-finding: 01.retry-backoff.js (this example is clean for its own rule; the code also has this other problem)
import axios from "axios";
import crypto from "crypto";

export async function charge(order) {
  const idempotencyKey = crypto.randomUUID();
  for (let attempt = 0; attempt < 3; attempt++) {
    try {
      return await axios.post("https://payments.internal/charge", order, {
        timeout: 2000,
        headers: { "Idempotency-Key": idempotencyKey },
      });
    } catch (err) {
      console.warn("charge attempt failed", attempt, err);
    }
  }
  throw new Error("charge failed");
}

export async function readQuotes(skus) {
  const out = [];
  for (const sku of skus) {
    try {
      out.push(await axios.get(`https://pricing.internal/${sku}`, { timeout: 500 }));
    } catch (err) {
      console.warn("quote failed", sku);
    }
  }
  return out;
}
