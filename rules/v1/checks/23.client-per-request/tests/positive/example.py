import httpx
import psycopg2
from fastapi import FastAPI

app = FastAPI()


@app.get("/quote/{sku}")
async def quote(sku: str):
    async with httpx.AsyncClient(timeout=5) as c:  # expect-finding
        return (await c.get(f"https://pricing/{sku}")).json()


@app.post("/orders")
def create_order(order: dict):
    conn = psycopg2.connect("dbname=shop")  # expect-finding
    return conn
