import Redis from "ioredis";

const cluster = new Redis.Cluster([{ host: "redis", port: 6379 }]);

export async function cart(user) {
  return cluster.mget(`cart:${user}`, `prices:${user}`); // expect-finding
}
