import { SQSClient, SendMessageBatchCommand } from "@aws-sdk/client-sqs";

const sqs = new SQSClient({});

export async function publish(queueUrl, events) {
  const Entries = events.map((e, i) => ({ Id: String(i), MessageBody: e }));
  await sqs.send(new SendMessageBatchCommand({ QueueUrl: queueUrl, Entries })); // expect-finding
}
