// check: 01.external-call-timeouts.js
import got from "got";

export async function quote(sku: string): Promise<unknown> {
  const res = await got.get(`https://pricing.internal/quote/${sku}`, { timeout: { request: 3000 } });
  return JSON.parse(res.body);
}
