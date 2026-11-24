import time

import psycopg


def record_payment(conn_factory, order_id, amount):
    while True:  # expect-finding
        conn = conn_factory()
        try:
            conn.execute("INSERT INTO payments (order_id, amount) VALUES (%s, %s)", (order_id, amount))
            conn.commit()
            break
        except psycopg.OperationalError:
            time.sleep(1)
