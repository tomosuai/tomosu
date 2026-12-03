# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

import psycopg2
import requests
from fastapi import FastAPI

app = FastAPI()
conn = psycopg2.connect("dbname=shop")


def lines(order_ids):
    out = []
    for oid in order_ids:
        cur = conn.cursor()
        cur.execute("SELECT * FROM lines WHERE order_id = %s", (oid,))
        out.extend(cur.fetchall())
    return out


def shipping_quote(order_ids):
    r = requests.post("https://ship.example/quote", json={"lines": lines(order_ids)}, timeout=5)
    r.raise_for_status()
    return r.json()


@app.post("/ship")
def ship(ids: str):
    return shipping_quote(ids.split(","))
