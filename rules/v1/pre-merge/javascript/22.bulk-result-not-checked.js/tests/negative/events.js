import { SQSClient, SendMessageBatchCommand } from "@aws-sdk/client-sqs";

const sqs = new SQSClient({});

export async function publish(queueUrl, events) {
  const Entries = events.map((e, i) => ({ Id: String(i), MessageBody: e }));
  const res = await sqs.send(new SendMessageBatchCommand({ QueueUrl: queueUrl, Entries }));
  if (res.Failed?.length) throw new Error(`${res.Failed.length} messages not sent`);
}
