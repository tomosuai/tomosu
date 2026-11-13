import axios from "axios";
import logger from "pino";

const log = logger();

export async function notify(event) {
  try {
    await axios.post("https://notify.internal/send", event, { timeout: 2000 });
  } catch (err) {
    log.error({ err }, "notify failed");
  }
}

export function shutdown(server) {
  try {
    server.close();
  } catch (err) {
  }
}

export async function enrich(items) {
  for (const item of items) {
    try {
      item.score = await score(item);
    } catch (err) {
      console.warn("score failed", err);
    }
  }
  return items;
}
