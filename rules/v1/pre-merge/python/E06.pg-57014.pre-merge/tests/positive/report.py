import psycopg
from psycopg import errors


def monthly_totals(conn):
    for attempt in range(5):  # expect-finding
        try:
            return conn.execute("SELECT customer_id, sum(amount) FROM payments GROUP BY customer_id").fetchall()
        except errors.QueryCanceled:
            continue
