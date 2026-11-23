import logging

import boto3

log = logging.getLogger(__name__)
sqs = boto3.client("sqs")


def publish(queue_url, events):
    entries = [{"Id": str(i), "MessageBody": e} for i, e in enumerate(events)]
    resp = sqs.send_message_batch(QueueUrl=queue_url, Entries=entries)
    for failed in resp.get("Failed", []):
        log.error("message %s not sent: %s", failed["Id"], failed["Code"])
