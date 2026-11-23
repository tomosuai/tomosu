import asyncio

background = set()


async def on_order(order):
    t = asyncio.create_task(send_receipt(order))
    background.add(t)
    t.add_done_callback(background.discard)
    async with asyncio.TaskGroup() as tg:
        tg.create_task(audit(order))


async def shutdown(conn):
    # Scheduled and then awaited, so the result and any error are seen.
    await asyncio.ensure_future(conn.close())
