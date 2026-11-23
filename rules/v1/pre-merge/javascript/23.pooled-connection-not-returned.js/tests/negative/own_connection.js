// allow-finding: 12.dlq-configured.js (this example is clean for its own rule; the code also has this other problem)
const amqp = require("amqplib");

// A connection opened for the life of the worker, closed on shutdown: nothing
// is borrowed from a pool, so an early exit drains nothing.
async function startWorker(queue) {
  const connection = await amqp.connect("amqp://broker.internal");
  const channel = await connection.createChannel();
  if (!queue) {
    return null;
  }
  process.once("SIGTERM", () => connection.close());
  await channel.assertQueue(queue, { durable: true });
  return channel;
}

module.exports = { startWorker };
