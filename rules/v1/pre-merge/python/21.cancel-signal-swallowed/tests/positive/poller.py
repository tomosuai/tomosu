import asyncio

import httpx


async def poll(client: httpx.AsyncClient, url):
    while True:
        try:
            await client.get(url, timeout=5)
            await asyncio.sleep(10)
        except asyncio.CancelledError:  # expect-finding
            pass
        except httpx.HTTPError:
            await asyncio.sleep(10)


async def consume(queue, handle):
    while True:
        try:
            item = await queue.get()
            await handle(item)
        except asyncio.CancelledError:  # expect-finding
            continue
