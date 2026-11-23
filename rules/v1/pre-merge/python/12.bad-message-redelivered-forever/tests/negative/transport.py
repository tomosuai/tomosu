import pika


class RetryingChannel(pika.channel.Channel):
    def basic_reject(self, delivery_tag=0, requeue=True):
        # A transport passing its caller's choice through, not a message handler.
        try:
            self.pending.remove(delivery_tag)
        except KeyError:
            super().basic_reject(delivery_tag, requeue)

    def basic_nack(self, delivery_tag=0, multiple=False, requeue=True):
        try:
            self.pending.remove(delivery_tag)
        except KeyError:
            self.fallback.basic_nack(delivery_tag=delivery_tag, multiple=multiple, requeue=requeue)


def on_message(ch, method, properties, body, policy):
    try:
        handle(body)
        ch.basic_ack(delivery_tag=method.delivery_tag)
    except Exception as err:
        # Whether to requeue is decided at run time, so it is not known here.
        ch.basic_reject(delivery_tag=method.delivery_tag, requeue=policy.should_requeue(err))


def handle(body):
    pass
