import axios from "axios";

export async function topProducts() {
  try {
    const { data } = await axios.get("https://catalog.internal/top", { timeout: 1000 });
    return data;
  } catch (err) { // expect-finding
    return [];
  }
}

export async function priceOf(sku) {
  try {
    const res = await fetch(`https://pricing.internal/${sku}`, { signal: AbortSignal.timeout(500) });
    return await res.json();
  } catch (err) { // expect-finding
    return null;
  }
}
