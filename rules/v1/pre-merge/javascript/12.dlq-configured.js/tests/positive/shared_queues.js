import amqp from "amqplib";

export async function setupBilling() {
  const conn = await amqp.connect("amqp://localhost");
  const ch = await conn.createChannel();
  await ch.assertQueue("billing", { durable: true, exclusive: false, autoDelete: false }); // expect-finding
  return ch;
}
