import asyncio
import time
import requests


async def handler(url):
    await asyncio.sleep(1)
    r = await asyncio.to_thread(requests.get, url, timeout=5)
    return r.json()


def sync_worker(url):
    time.sleep(1)
    return requests.get(url, timeout=5)


async def outer():
    def inner():
        time.sleep(1)
    return await asyncio.to_thread(inner)
