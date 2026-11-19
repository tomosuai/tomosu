import axios from "axios";

const client = axios.create({ timeout: 5000 });

export async function charge(amount) {
  const res = await fetch("https://payments.internal/charge", {
    method: "POST",
    body: JSON.stringify({ amount }),
    signal: AbortSignal.timeout(10_000),
  });
  return res.json();
}

export async function quote(sku) {
  const { data } = await axios.get(`https://pricing.internal/quote/${sku}`, { timeout: 3000 });
  return data;
}

export async function notify(event) {
  return client.post("https://notify.internal/send", event, { timeout: 2000 });
}

export function localWork(items) {
  return items.map((i) => i.id);
}

// Calls through an instance created with a timeout are already configured,
// even though the call itself passes no options.
export async function session() {
  return client.get("https://accounts.internal/session");
}
