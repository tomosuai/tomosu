import amqp from "amqplib";

export async function start() {
  const conn = await amqp.connect("amqp://localhost");
  const ch = await conn.createChannel();
  await ch.prefetch(10);
  await ch.consume("orders", async (msg) => {
    try {
      await handle(msg);
      ch.ack(msg);
    } catch (err) {
      ch.nack(msg); // expect-finding
    }
  });
}

async function handle(msg) {}
