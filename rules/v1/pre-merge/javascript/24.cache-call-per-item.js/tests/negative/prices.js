import Redis from "ioredis";

const redis = new Redis({ host: "cache", commandTimeout: 1000 });
const cache = new Map();

export async function prices(skus) {
  const values = await redis.mget(skus.map((s) => `price:${s}`));
  return Object.fromEntries(skus.map((s, i) => [s, values[i]]));
}

export async function warm(skus) {
  const pipe = redis.pipeline();
  for (const sku of skus) {
    pipe.get(`price:${sku}`);
  }
  return pipe.exec();
}

export function recent(skus) {
  const out = [];
  for (const sku of skus) {
    out.push(cache.get(sku));
  }
  return out;
}
