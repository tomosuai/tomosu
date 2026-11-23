import Redis from "ioredis";

const redis = new Redis();

export async function resetPrices() {
  const keys = await redis.keys("prices:*");
  if (keys.length) await redis.unlink(...keys);
}
