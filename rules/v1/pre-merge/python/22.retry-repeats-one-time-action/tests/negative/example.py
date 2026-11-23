# allow-finding: 01.retry-backoff (this example is clean for its own rule; the code also has this other problem)
import uuid
import httpx


async def pay(url, order):
    key = str(uuid.uuid4())
    async with httpx.AsyncClient(timeout=10) as c:
        for attempt in range(3):
            try:
                r = await c.post(url, json=order, headers={"Idempotency-Key": key})
                return r.json()
            except httpx.TransportError:
                continue


async def read(url):
    async with httpx.AsyncClient(timeout=10) as c:
        for attempt in range(3):
            try:
                return (await c.get(url)).json()
            except httpx.TransportError:
                continue
