import pika


def declare_audit(channel: pika.adapters.blocking_connection.BlockingChannel) -> None:
    channel.queue_declare(
        queue="audit-log",
        durable=True,
        arguments={"x-queue-type": "stream", "x-max-age": "7D"},
    )
