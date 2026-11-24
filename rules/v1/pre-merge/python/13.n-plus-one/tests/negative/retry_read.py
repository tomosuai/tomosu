import time

import psycopg


def read_balance(conn, account):
    # A retry loop: the query runs once when it succeeds, not once per row.
    for attempt in range(3):
        try:
            return conn.execute("SELECT balance FROM accounts WHERE id = %s", (account,)).fetchone()
        except psycopg.OperationalError:
            conn.rollback()
            time.sleep(2 ** attempt)
