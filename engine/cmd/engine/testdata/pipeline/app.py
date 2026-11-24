import psycopg2
import requests
from fastapi import FastAPI

app = FastAPI()
conn = psycopg2.connect("dbname=shop")


def save_order(order_id):
    cur = conn.cursor()
    cur.execute("INSERT INTO orders (id) VALUES (%s)", (order_id,))
    conn.commit()


@app.post("/orders")
def create_order(order_id: int):
    save_order(order_id)
    return {"ok": True}


def load_items(order_ids):
    items = []
    for oid in order_ids:
        cur = conn.cursor()
        cur.execute("SELECT * FROM items WHERE order_id = %s", (oid,))
        items.extend(cur.fetchall())
    return items


@app.get("/items")
def list_items(ids: str):
    return load_items(ids.split(","))


@app.post("/charge")
def charge(amount: int):
    resp = requests.post("https://pay.example/charge", json={"amount": amount})
    return resp.json()


def register(email):
    cur = conn.cursor()
    try:
        cur.execute("INSERT INTO accounts (email) VALUES (%s)", (email,))
        conn.commit()
    except psycopg2.errors.UniqueViolation:
        conn.rollback()
        return {"email": email}
    return {"email": email}


@app.post("/signup")
def signup(email: str):
    return register(email)


from redis.cluster import RedisCluster
from redis.exceptions import TryAgainError

cache = RedisCluster(host="cache", port=6379)


def add_to_cart(cart_id, sku):
    while True:
        try:
            cache.hincrby("cart:" + cart_id, sku, 1)
            return
        except TryAgainError:
            continue


@app.post("/cart")
def cart(cart_id: str, sku: str):
    add_to_cart(cart_id, sku)
    return {"ok": True}
