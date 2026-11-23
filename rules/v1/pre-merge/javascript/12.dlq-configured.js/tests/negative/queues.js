import amqp from "amqplib";

export async function setup() {
  const conn = await amqp.connect("amqp://localhost");
  const ch = await conn.createChannel();
  await ch.assertQueue("orders", { durable: true, deadLetterExchange: "orders.dlx" });
  await ch.assertQueue("", { exclusive: true });
  return ch;
}
