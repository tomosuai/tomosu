import Redis from "ioredis";

const redis = new Redis({ host: "cache" });

export async function publish(event) {
  await redis.xadd("events", "MAXLEN", "~", 100000, "*", "type", event.type, "id", event.id);
}
