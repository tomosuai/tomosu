import amqp from "amqplib";

export async function start() {
  const conn = await amqp.connect("amqp://localhost");
  const ch = await conn.createChannel();
  await ch.prefetch(10);
  await ch.consume("orders", (msg) => ch.ack(msg));
}
