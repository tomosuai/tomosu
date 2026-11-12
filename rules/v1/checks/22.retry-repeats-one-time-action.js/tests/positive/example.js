import axios from "axios";

export async function charge(order) {
  for (let attempt = 0; attempt < 3; attempt++) { // expect-finding
    try {
      return await axios.post("https://payments.internal/charge", order, { timeout: 2000 });
    } catch (err) {
      console.warn("charge attempt failed", attempt, err);
    }
  }
  throw new Error("charge failed");
}
