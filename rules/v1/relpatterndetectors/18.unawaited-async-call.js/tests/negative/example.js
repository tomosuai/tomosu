import axios from "axios";

export async function checkout(order) {
  await axios.post("https://audit.internal/events", order, { timeout: 1000 });
  return { ok: true };
}

export function fireAndForget(order) {
  axios
    .post("https://audit.internal/events", order, { timeout: 1000 })
    .catch((err) => console.error("audit failed", err));
}

export async function both(a, b) {
  const first = axios.get(a, { timeout: 1000 });
  const second = axios.get(b, { timeout: 1000 });
  return Promise.all([first, second]);
}

export function sync(items) {
  items.forEach((i) => console.log(i));
}
