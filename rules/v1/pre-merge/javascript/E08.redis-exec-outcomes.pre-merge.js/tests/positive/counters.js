import Redis from "ioredis";

const redis = new Redis();

export async function bump(user) {
  await redis.multi().incr(`visits:${user}`).lpush(`log:${user}`, "visit").exec(); // expect-finding
}
