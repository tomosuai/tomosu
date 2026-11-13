import axios from "axios";

export async function sync(order) {
  try {
    await axios.post("https://erp.internal/orders", order, { timeout: 2000 });
  } catch (err) { // expect-finding
    // TODO: queue the order for a later attempt
    return { queued: false };
  }
}
