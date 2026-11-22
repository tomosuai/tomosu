import amqp from "amqplib";

export async function startBilling() {
  const conn = await amqp.connect("amqp://localhost");
  const ch = await conn.createChannel();
  await ch.qos(25);
  await ch.consume("invoices", (msg) => ch.ack(msg));
}
