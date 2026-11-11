"""Demo shop service.

This code is deliberately unreliable. Each endpoint plants one of the
problems the engine should find before merge and see in production
(CLAUDE.md §16). Do not copy these patterns.
"""

import logging
import os
import sqlite3
import time

import openai
import requests
from fastapi import FastAPI, HTTPException

PARTNERS = os.environ.get("PARTNERS_URL", "http://localhost:8001")

app = FastAPI(title="demo-shop")
log = logging.getLogger("shop")
log.setLevel(logging.INFO)
logging.basicConfig(level=logging.INFO)

ai = openai.OpenAI(base_url=PARTNERS + "/v1", api_key="demo-key", max_retries=0)


class Cache:
    """A tiny in-process cache with expiry, standing in for Redis."""

    def __init__(self):
        self._data = {}

    def get(self, key):
        value, expires = self._data.get(key, (None, 0))
        return value if expires > time.time() else None

    def set(self, key, value, ttl=5):
        self._data[key] = (value, time.time() + ttl)


cache = Cache()


def db():
    conn = sqlite3.connect("/tmp/demo-shop.db")
    conn.execute("CREATE TABLE IF NOT EXISTS orders (id INTEGER PRIMARY KEY, customer TEXT)")
    conn.execute("CREATE TABLE IF NOT EXISTS order_lines (order_id INTEGER, sku TEXT, qty INTEGER)")
    if conn.execute("SELECT count(*) FROM orders").fetchone()[0] == 0:
        for i in range(1, 21):
            conn.execute("INSERT INTO orders (id, customer) VALUES (?, ?)", (i, f"customer-{i}"))
            conn.execute("INSERT INTO order_lines (order_id, sku, qty) VALUES (?, ?, ?)", (i, f"sku-{i % 5}", 1 + i % 3))
        conn.commit()
    return conn


# Planted: 22 retries a payment without an idempotency key, and 01 retries
# with no backoff and no timeout on the outbound call.
@app.post("/checkout")
def checkout(order: dict):
    log.info("checkout started for %s items", len(order.get("items", [])))
    for attempt in range(3):
        try:
            resp = requests.post(PARTNERS + "/charge", json=order)
            resp.raise_for_status()
            return {"status": "paid", "attempts": attempt + 1}
        except requests.RequestException:
            log.warning("payment attempt %d failed", attempt + 1)
            continue
    log.error("payment failed after %d attempts", 3)
    raise HTTPException(status_code=502, detail="payment failed")


# Planted: 01 outbound call with no timeout.
@app.get("/quote/{sku}")
def quote(sku: str):
    price = requests.get(PARTNERS + "/price/" + sku).json()["price"]
    return {"sku": sku, "price": price}


# Planted: 13 N+1 queries, one per order.
@app.get("/orders")
def orders():
    conn = db()
    result = []
    for (order_id, customer) in conn.execute("SELECT id, customer FROM orders").fetchall():
        cur = conn.execute("SELECT sku, qty FROM order_lines WHERE order_id = ?", (order_id,))
        result.append({"id": order_id, "customer": customer, "lines": cur.fetchall()})
    return result


# Planted: 24 cache stampede: every request that misses recomputes.
@app.get("/products/top")
def top_products():
    value = cache.get("top")
    if value is None:
        time.sleep(0.3)  # an expensive query
        value = ["sku-1", "sku-2", "sku-3"]
        cache.set("top", value)
    return value


# Planted: 27 the error is swallowed: nothing is logged or counted.
@app.post("/notify")
def notify(event: dict):
    try:
        requests.post(PARTNERS + "/notify", json=event, timeout=2).raise_for_status()
    except Exception:
        pass
    return {"queued": True}


# Planted: E18 retries an AI provider's rate limit without waiting for the
# delay it asks for.
@app.post("/summarize")
def summarize(doc: dict):
    for attempt in range(4):
        try:
            r = ai.chat.completions.create(model="demo-model", messages=[{"role": "user", "content": doc.get("text", "")}])
            return {"summary": r.choices[0].message.content}
        except openai.RateLimitError:
            log.warning("rate limited by the AI provider")
            continue
    raise HTTPException(status_code=503, detail="AI provider busy")


@app.get("/health")
def health():
    return {"ok": True}
