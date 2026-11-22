import amqp from "amqplib";

export async function setupReplies(isPrivate) {
  const conn = await amqp.connect("amqp://localhost");
  const ch = await conn.createChannel();
  await ch.assertQueue("replies", { exclusive: isPrivate });
  await ch.assertQueue("events.tail", { autoDelete: true });
  return ch;
}
