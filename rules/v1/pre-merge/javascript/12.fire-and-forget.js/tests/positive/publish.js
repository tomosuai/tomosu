import { Kafka } from "kafkajs";

const kafka = new Kafka({ clientId: "shop", brokers: ["localhost:9092"] });
const producer = kafka.producer();

export function publishOrder(order) {
  producer.send({ topic: "orders", messages: [{ value: JSON.stringify(order) }] }); // expect-finding
}
