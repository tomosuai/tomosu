import asyncio


async def pump(requests: asyncio.Queue, out: asyncio.Queue):
    # `requests` here is a queue of work items, not the HTTP library.
    while True:
        item = await requests.get()
        await out.put(item)
