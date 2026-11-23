import axios from "axios";

export async function getRates() {
  const res = await axios.get("https://rates.example.invalid/latest", { timeout: 30000 });
  return res.data;
}

export async function getUser(id) {
  const signal = AbortSignal.timeout(10000);
  const res = await fetch(`https://users.example.invalid/${id}`, { signal });
  return res.json();
}
