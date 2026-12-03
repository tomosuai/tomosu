# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

import psycopg
from fastapi import FastAPI

app = FastAPI()


def register(conn, email):
    try:
        conn.execute("INSERT INTO accounts (email) VALUES (%s)", (email,))
        conn.commit()
    except psycopg.errors.UniqueViolation:
        conn.rollback()
        return {"email": email}
    return {"email": email}


@app.post("/signup")
def signup(email: str):
    conn = psycopg.connect("dbname=shop")
    return register(conn, email)
