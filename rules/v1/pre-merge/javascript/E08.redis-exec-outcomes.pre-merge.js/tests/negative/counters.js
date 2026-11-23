import Redis from "ioredis";

const redis = new Redis();

export async function bump(user) {
  const results = await redis.multi().incr(`visits:${user}`).lpush(`log:${user}`, "visit").exec();
  const failed = results.filter(([err]) => err);
  if (failed.length) throw failed[0][0];
}
