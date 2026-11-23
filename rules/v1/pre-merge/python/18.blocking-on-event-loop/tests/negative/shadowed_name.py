import asyncio


async def drain(requests: asyncio.Queue, sink: list):
    # `requests` is a queue of work here, and its get() is awaited.
    while not requests.empty():
        sink.append(await requests.get())
