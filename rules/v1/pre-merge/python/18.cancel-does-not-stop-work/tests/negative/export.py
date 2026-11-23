import asyncio


async def export(client, report):
    return await asyncio.wait_for(client.render(report), timeout=10)
