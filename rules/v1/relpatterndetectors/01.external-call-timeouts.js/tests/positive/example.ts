// check: 01.external-call-timeouts.js
import got from "got";

interface Quote {
  price: number;
}

export async function quote(sku: string): Promise<Quote> {
  const res = await got.get(`https://pricing.internal/quote/${sku}`); // expect-finding
  return JSON.parse(res.body) as Quote;
}
