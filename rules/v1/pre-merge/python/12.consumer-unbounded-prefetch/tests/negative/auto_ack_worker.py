import pika


def stream_metrics(on_metric):
    connection = pika.BlockingConnection(pika.ConnectionParameters("broker"))
    channel = connection.channel()
    # Fire-and-forget telemetry: the broker drops each message once delivered.
    channel.basic_consume(queue="metrics", on_message_callback=on_metric, auto_ack=True)
    channel.start_consuming()
