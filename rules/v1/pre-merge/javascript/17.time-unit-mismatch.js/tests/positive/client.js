import axios from "axios";

export async function getRates() {
  const res = await axios.get("https://rates.example.invalid/latest", { timeout: 30 }); // expect-finding
  return res.data;
}

export async function getUser(id) {
  const signal = AbortSignal.timeout(10); // expect-finding
  const res = await fetch(`https://users.example.invalid/${id}`, { signal });
  return res.json();
}
