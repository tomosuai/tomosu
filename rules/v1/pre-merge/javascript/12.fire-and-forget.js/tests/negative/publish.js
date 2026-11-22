import { Kafka } from "kafkajs";

const kafka = new Kafka({ clientId: "shop", brokers: ["localhost:9092"] });
const producer = kafka.producer();

export async function publishOrder(order) {
  await producer.send({ topic: "orders", messages: [{ value: JSON.stringify(order) }] });
}

export function publishAudit(entry) {
  producer.send({ topic: "audit", messages: [{ value: JSON.stringify(entry) }] }).catch(report);
}

function report(err) {}
