"""Demo shop service.

This code is deliberately unreliable. Each endpoint plants one of the
problems the engine should find before merge and see in production
(CLAUDE.md §16). Do not copy these patterns.
"""

import functools
import logging
import os
import queue
import sqlite3
import threading
import time

import openai
import pika  # noqa: F401  the queue handler below has a pika callback's shape
import requests
from fastapi import FastAPI, HTTPException
from opentelemetry import trace

# Each dependency has its own address, as in a real system; in the demo they
# are all served by the partners container.
PARTNERS = os.environ.get("PARTNERS_URL", "http://localhost:8001")
PAYMENTS = os.environ.get("PAYMENTS_URL", PARTNERS)
PRICING = os.environ.get("PRICING_URL", PARTNERS)
NOTIFICATIONS = os.environ.get("NOTIFICATIONS_URL", PARTNERS)
AI_PROVIDER = os.environ.get("AI_PROVIDER_URL", PARTNERS)

app = FastAPI(title="demo-shop")
log = logging.getLogger("shop")
log.setLevel(logging.INFO)
logging.basicConfig(level=logging.INFO)

ai = openai.OpenAI(base_url=AI_PROVIDER + "/v1", api_key="demo-key", max_retries=0)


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
            resp = requests.post(PAYMENTS + "/charge", json=order)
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
    price = requests.get(PRICING + "/price/" + sku).json()["price"]
    return {"sku": sku, "price": price}


# Planted: 13 N+1 queries, one per order.
@app.get("/orders")
def orders():
    cur = db().cursor()
    result = []
    for (order_id, customer) in cur.execute("SELECT id, customer FROM orders").fetchall():
        lines = cur.execute("SELECT sku, qty FROM order_lines WHERE order_id = ?", (order_id,)).fetchall()
        result.append({"id": order_id, "customer": customer, "lines": lines})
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
        requests.post(NOTIFICATIONS + "/notify", json=event, timeout=2).raise_for_status()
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


# Planted: E06 a duplicate key is reported as success, whoever the existing
# customer is.
@app.post("/signup")
def signup(user: dict):
    # Customers live in their own file, so sign-ups never wait on order reads.
    conn = sqlite3.connect("/tmp/demo-shop-customers.db", timeout=5)
    cur = conn.cursor()
    cur.execute("CREATE TABLE IF NOT EXISTS customers (email TEXT PRIMARY KEY)")
    try:
        cur.execute("INSERT INTO customers (email) VALUES (?)", (user.get("email", ""),))
        conn.commit()
    except sqlite3.IntegrityError:
        return {"ok": True}
    return {"ok": True}


# Planted: 23 a cache with no size limit, one entry per customer and sku:
# memory grows for the life of the process.
@functools.lru_cache(maxsize=None)
def price_for(sku, customer):
    return 10 + len(sku) + len(customer) % 7


@app.get("/price/{sku}")
def price(sku: str, customer: str = "guest"):
    return {"sku": sku, "price": price_for(sku, customer)}


# Planted: 12 a message that always fails is put straight back on the queue
# and redelivered forever. An in-process queue stands in for RabbitMQ; the
# handler has the same shape as a pika callback.
class Channel:
    def __init__(self):
        self.q = queue.Queue()

    def basic_ack(self, delivery_tag):
        pass

    def basic_reject(self, delivery_tag, requeue=False):
        if requeue:
            self.q.put(delivery_tag)


orders_channel = Channel()
tracer = trace.get_tracer("shop.consumer")


def on_message(ch, method, properties, body):
    try:
        if not body.get("customer"):
            raise ValueError("order without a customer")
        ch.basic_ack(delivery_tag=method)
    except ValueError:
        ch.basic_reject(delivery_tag=method, requeue=True)
        raise


def consume_orders():
    messages = {}
    while True:
        tag = orders_channel.q.get()
        body = messages.setdefault(tag, {"customer": "" if tag == "poison" else "c-1"})
        attrs = {"messaging.system": "demo-queue", "messaging.destination.name": "orders", "messaging.operation.type": "process",
                 "code.function.name": "on_message", "code.file.path": "app.py"}
        try:
            # The span records the failure, as a queue library's instrumentation would.
            with tracer.start_as_current_span("orders process", kind=trace.SpanKind.CONSUMER, attributes=attrs):
                on_message(orders_channel, tag, None, body)
        except ValueError:
            pass
        time.sleep(0.5)


@app.post("/orders/queue")
def queue_order(order: dict):
    orders_channel.q.put(order.get("tag", "ok"))
    return {"queued": True}


@app.on_event("startup")
def start_consumer():
    orders_channel.q.put("poison")
    threading.Thread(target=consume_orders, daemon=True).start()


@app.get("/health")
def health():
    return {"ok": True}
