# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

import logging

import psycopg
from fastapi import FastAPI

app = FastAPI()
log = logging.getLogger(__name__)


def save_order(conn, order_id):
    conn.execute("INSERT INTO orders (id) VALUES (%s)", (order_id,))
    conn.commit()


def audit(event):
    try:
        send(event)
    except Exception:
        pass


def send(event):
    return event


@app.post("/orders")
def create_order(order_id: int):
    conn = psycopg.connect("dbname=shop")
    save_order(conn, order_id)
    audit({"order": order_id})
    return {"ok": True}
