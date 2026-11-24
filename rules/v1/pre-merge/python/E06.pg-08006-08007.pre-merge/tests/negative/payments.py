import time

import psycopg


def record_payment(conn_factory, request_id, order_id, amount):
    for attempt in range(3):
        conn = conn_factory()
        try:
            conn.execute(
                "INSERT INTO payments (request_id, order_id, amount) VALUES (%s, %s, %s) ON CONFLICT (request_id) DO NOTHING",
                (request_id, order_id, amount),
            )
            conn.commit()
            return
        except psycopg.OperationalError:
            conn.close()
            time.sleep(2 ** attempt)


def read_balance(conn_factory, account):
    for attempt in range(3):
        conn = conn_factory()
        try:
            return conn.execute("SELECT balance FROM accounts WHERE id = %s", (account,)).fetchone()
        except psycopg.OperationalError:
            conn.close()
            time.sleep(1)
