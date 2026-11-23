import Redis from "ioredis";

const redis = new Redis();

export async function resetPrices() {
  await redis.flushdb(); // expect-finding
}
