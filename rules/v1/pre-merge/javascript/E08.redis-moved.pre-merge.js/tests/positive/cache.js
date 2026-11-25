import Redis from "ioredis";
import { createClient } from "redis";

export const sessions = new Redis({ host: "sessions.abc123.clustercfg.use1.cache.amazonaws.com", port: 6379, tls: {} }); // expect-finding
export const carts = createClient({ url: "redis://redis-cluster:6379" }); // expect-finding
