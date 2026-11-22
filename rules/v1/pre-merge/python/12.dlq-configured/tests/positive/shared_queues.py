import aio_pika
import pika


def declare_billing(channel):
    channel.queue_declare(queue="billing", durable=True, exclusive=False, auto_delete=False)  # expect-finding


async def declare_refunds(connection: aio_pika.abc.AbstractRobustConnection):
    channel = await connection.channel()
    return await channel.declare_queue("refunds", durable=True, exclusive=False)  # expect-finding
