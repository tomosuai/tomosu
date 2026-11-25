import Redis from "ioredis";
import { createClient } from "redis";

export const sessions = new Redis.Cluster([{ host: "sessions.abc123.clustercfg.use1.cache.amazonaws.com", port: 6379 }]);
export const carts = createClient({ url: "redis://cache:6379" });
