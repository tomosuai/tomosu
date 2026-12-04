# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

from fastapi import FastAPI
from psycopg import errors
import psycopg

app = FastAPI()


def monthly_totals(conn):
    for attempt in range(5):
        try:
            return conn.execute("SELECT customer_id, sum(amount) FROM payments GROUP BY customer_id").fetchall()
        except errors.QueryCanceled:
            continue


@app.get("/report")
def report():
    return monthly_totals(psycopg.connect("dbname=shop"))
