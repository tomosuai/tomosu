import time

from psycopg import errors


class ReportTooSlow(Exception):
    pass


def monthly_totals(conn):
    for attempt in range(3):
        try:
            return conn.execute("SELECT customer_id, sum(amount) FROM payments GROUP BY customer_id").fetchall()
        except errors.QueryCanceled as e:
            raise ReportTooSlow() from e
        except errors.SerializationFailure:
            time.sleep(0.1)
