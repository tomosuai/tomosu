import time

from psycopg import errors


def transfer(conn, src, dst, amount):
    for attempt in range(5):
        try:
            with conn.transaction():
                conn.execute("SET TRANSACTION ISOLATION LEVEL SERIALIZABLE")
                conn.execute("UPDATE accounts SET balance = balance - %s WHERE id = %s", (amount, src))
                conn.execute("UPDATE accounts SET balance = balance + %s WHERE id = %s", (amount, dst))
            return
        except (errors.SerializationFailure, errors.DeadlockDetected):
            time.sleep(0.05 * (attempt + 1))
    raise RuntimeError("transfer kept conflicting")


def report(conn):
    conn.execute("SET TRANSACTION ISOLATION LEVEL READ COMMITTED")
    return conn.execute("SELECT count(*) FROM orders").fetchone()
