import pika


def handle(body):
    if not body:
        raise ValueError("empty order")


def on_message(ch, method, properties, body):
    try:
        handle(body)
        ch.basic_ack(delivery_tag=method.delivery_tag)
    except ValueError:
        ch.basic_reject(delivery_tag=method.delivery_tag, requeue=True)
