import aio_pika


async def on_invoice(message: aio_pika.abc.AbstractIncomingMessage):
    try:
        await render(message.body)
        await message.ack()
    except ValueError:
        await message.nack()  # expect-finding
    except Exception:
        await message.reject(requeue=True)  # expect-finding


async def render(body):
    pass
