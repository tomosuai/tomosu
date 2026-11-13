import axios from "axios";
import pino from "pino";

const log = pino();

export async function sync(order) {
  try {
    await axios.post("https://erp.internal/orders", order, { timeout: 2000 });
  } catch (err) {
    // TODO: queue the order for a later attempt
    log.error({ err }, "erp sync failed");
    throw err;
  }
}

export async function syncQuietly(order) {
  try {
    await axios.post("https://erp.internal/orders", order, { timeout: 2000 });
  } catch (err) {
    // retried by the nightly job
    log.warn({ err }, "erp sync failed");
  }
}
