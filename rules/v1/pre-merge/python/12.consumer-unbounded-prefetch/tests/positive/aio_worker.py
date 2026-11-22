import aio_pika


async def drain_invoices(url):  # expect-finding
    connection = await aio_pika.connect_robust(url)
    async with connection:
        channel = await connection.channel()
        invoices = await channel.declare_queue("invoices", durable=True)
        async with invoices.iterator() as stream:
            async for message in stream:
                async with message.process():
                    await bill(message.body)


async def bill(body):
    pass
