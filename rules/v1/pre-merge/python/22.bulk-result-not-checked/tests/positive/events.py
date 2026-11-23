import boto3

sqs = boto3.client("sqs")


def publish(queue_url, events):
    entries = [{"Id": str(i), "MessageBody": e} for i, e in enumerate(events)]
    sqs.send_message_batch(QueueUrl=queue_url, Entries=entries)  # expect-finding
