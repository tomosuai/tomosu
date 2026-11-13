import asyncio
from aiohttp import web


async def stream(request, queue, stop):
    # A server streaming loop: writes to its own response, not a retried client call.
    response = web.StreamResponse()
    await response.prepare(request)
    while True:
        try:
            payload = await asyncio.wait_for(queue.get(), 10)
            if payload is stop:
                break
            await response.write(payload)
        except TimeoutError:
            await response.write(b"ping")
    return response
