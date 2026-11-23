# allow-finding: 12.dlq-configured (this example is clean for its own rule; the code also has this other problem)
import aio_pika


async def drain_invoices(url):
    connection = await aio_pika.connect_robust(url)
    async with connection:
        channel = await connection.channel()
        await channel.set_qos(prefetch_count=20)
        invoices = await channel.declare_queue("invoices", durable=True)
        async with invoices.iterator() as stream:
            async for message in stream:
                async with message.process():
                    await bill(message.body)


async def bill(body):
    pass
