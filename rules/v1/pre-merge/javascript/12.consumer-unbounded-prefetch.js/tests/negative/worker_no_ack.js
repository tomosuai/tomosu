const amqp = require("amqplib");

async function streamMetrics(onMetric) {
  const conn = await amqp.connect("amqp://broker");
  const ch = await conn.createChannel();
  // Fire-and-forget telemetry: the broker drops each message once delivered.
  await ch.consume("metrics", onMetric, { noAck: true });
}
