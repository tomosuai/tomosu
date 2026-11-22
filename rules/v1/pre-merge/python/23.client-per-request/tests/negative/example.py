# allow-finding: 11.rate-limiting-middleware (this example is clean for its own rule; the code also has this other problem)
import httpx
from fastapi import FastAPI

app = FastAPI()
client = httpx.AsyncClient(timeout=5)


@app.get("/quote/{sku}")
async def quote(sku: str):
    return (await client.get(f"https://pricing/{sku}")).json()


def batch_job():
    with httpx.Client(timeout=5) as c:
        return c.get("https://pricing/all").json()
