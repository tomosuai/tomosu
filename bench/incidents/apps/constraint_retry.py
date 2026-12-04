# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

import time

from fastapi import FastAPI
from psycopg import errors
import psycopg

app = FastAPI()


def save_line(conn, order_id, sku):
    for attempt in range(3):
        try:
            conn.execute("INSERT INTO order_lines (order_id, sku) VALUES (%s, %s)", (order_id, sku))
            conn.commit()
            return
        except errors.ForeignKeyViolation:
            conn.rollback()
            time.sleep(1)


@app.post("/lines")
def add_line(order_id: int, sku: str):
    save_line(psycopg.connect("dbname=shop"), order_id, sku)
    return {"ok": True}
