# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

import psycopg2
from fastapi import FastAPI

app = FastAPI()
conn = psycopg2.connect("dbname=shop")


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
