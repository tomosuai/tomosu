import aio_pika
from kombu.mixins import ConsumerMixin


class InvoiceWorker(ConsumerMixin):
    def on_invoice(self, body, message):
        try:
            render(body)
            message.ack()
        except Exception:
            # kombu's reject() drops the message unless requeue=True is passed.
            message.reject()


async def on_receipt(message: aio_pika.abc.AbstractIncomingMessage):
    try:
        render(message.body)
        await message.ack()
    except Exception:
        # aio-pika's reject() defaults to requeue=False.
        await message.reject()


def render(body):
    pass
