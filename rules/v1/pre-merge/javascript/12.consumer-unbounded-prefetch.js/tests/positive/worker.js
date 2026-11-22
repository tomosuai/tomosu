import amqp from "amqplib";

export async function start() { // expect-finding
  const conn = await amqp.connect("amqp://localhost");
  const ch = await conn.createChannel();
  await ch.consume("orders", (msg) => ch.ack(msg));
}
