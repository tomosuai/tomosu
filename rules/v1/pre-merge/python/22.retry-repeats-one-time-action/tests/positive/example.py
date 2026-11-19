import httpx


async def pay(client: httpx.AsyncClient, url, order):
    async with httpx.AsyncClient(timeout=10) as c:
        for attempt in range(3):  # expect-finding
            try:
                r = await c.post(url, json=order)
                return r.json()
            except httpx.TransportError:
                continue
