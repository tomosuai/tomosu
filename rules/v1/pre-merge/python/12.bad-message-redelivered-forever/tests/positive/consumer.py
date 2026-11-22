import pika


def on_message(ch, method, properties, body):
    try:
        handle(body)
        ch.basic_ack(delivery_tag=method.delivery_tag)
    except ValueError:
        ch.basic_reject(delivery_tag=method.delivery_tag, requeue=True)  # expect-finding
    except KeyError:
        ch.basic_nack(method.delivery_tag, False, True)  # expect-finding
    except Exception:
        ch.basic_nack(delivery_tag=method.delivery_tag)  # expect-finding


def handle(body):
    pass
