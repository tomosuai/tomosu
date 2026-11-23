import asyncio
import logging

import httpx

logger = logging.getLogger(__name__)


async def poll(client: httpx.AsyncClient, url):
    while True:
        try:
            await client.get(url, timeout=5)
            await asyncio.sleep(10)
        except asyncio.CancelledError:
            logger.info("poller stopping")
            raise
        except Exception:
            logger.exception("poll failed")
            await asyncio.sleep(10)


async def stop_all(tasks):
    for task in tasks:
        task.cancel()
        try:
            await task
        except asyncio.CancelledError:
            pass


async def finish(task):
    cancellation = None
    while not task.done():
        try:
            await asyncio.shield(task)
        except asyncio.CancelledError as exc:
            cancellation = cancellation or exc
    if cancellation:
        raise cancellation


async def worker(queue, handle):
    while True:
        try:
            await handle(await queue.get())
        except asyncio.CancelledError:
            break
