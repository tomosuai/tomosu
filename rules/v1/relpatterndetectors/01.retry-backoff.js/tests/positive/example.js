import axios from "axios";

export async function charge(order) {
  for (let attempt = 0; attempt < 4; attempt++) { // expect-finding
    try {
      return await axios.post("https://payments.internal/charge", order, { timeout: 2000 });
    } catch (err) {
      console.warn("payment attempt failed", attempt);
    }
  }
  throw new Error("payment failed");
}
