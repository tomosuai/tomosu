import asyncio


async def on_order(order):
    asyncio.create_task(send_receipt(order))  # expect-finding
    loop = asyncio.get_running_loop()
    loop.create_task(audit(order))  # expect-finding
