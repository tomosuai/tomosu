import amqp from "amqplib";

export async function declareAll() {
  const conn = await amqp.connect("amqp://localhost");
  const ch = await conn.createChannel();
  await ch.assertQueue("audit-log", {
    durable: true,
    arguments: { "x-queue-type": "stream", "x-max-age": "7D" },
  });
  await ch.assertQueue("invoices", {
    durable: true,
    arguments: { "x-dead-letter-exchange": "invoices.dlx" },
  });
  return ch;
}
