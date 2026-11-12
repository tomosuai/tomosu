import axios from "axios";

export async function checkout(order) {
  axios.post("https://audit.internal/events", order, { timeout: 1000 }); // expect-finding
  return { ok: true };
}

export async function cleanup(path) {
  fs.promises.unlink(path); // expect-finding
}
