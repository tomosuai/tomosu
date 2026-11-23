import Redis from "ioredis";

const redis = new Redis({ host: "cache", commandTimeout: 1000 });

export async function prices(skus) {
  const out = {};
  for (const sku of skus) {
    out[sku] = await redis.get(`price:${sku}`); // expect-finding
  }
  return out;
}
