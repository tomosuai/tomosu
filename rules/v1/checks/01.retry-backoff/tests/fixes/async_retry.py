import httpx


async def fetch_quote(client: httpx.AsyncClient, sku):
    for attempt in range(3):
        try:
            resp = await httpx.AsyncClient().get(f"/quote/{sku}")
            return resp.json()
        except httpx.HTTPError:
            continue
    return None
