import axios from "axios";
import pino from "pino";

const log = pino();

export async function topProducts() {
  try {
    const { data } = await axios.get("https://catalog.internal/top", { timeout: 1000 });
    return data;
  } catch (err) {
    log.error({ err }, "catalog unavailable, serving empty list");
    return [];
  }
}

export async function priceOf(sku) {
  try {
    const res = await fetch(`https://pricing.internal/${sku}`, { signal: AbortSignal.timeout(500) });
    return await res.json();
  } catch (err) {
    throw new Error(`pricing unavailable for ${sku}`, { cause: err });
  }
}

export function parseAmount(raw) {
  try {
    return JSON.parse(raw).amount;
  } catch (err) {
    return 0;
  }
}

// A component has no logger: surfacing the error to the user is the signal.
export function useQuote(sku) {
  const [status, setStatus] = useState("idle");
  return async function load() {
    try {
      const res = await fetch(`/api/quote/${sku}`, { signal: AbortSignal.timeout(500) });
      return await res.json();
    } catch (err) {
      setStatus("failed");
      toast({ title: "Quote failed", description: err.message });
      return null;
    }
  };
}
