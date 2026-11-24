import time

from psycopg import errors


def save_line(conn, order_id, sku, qty):
    for attempt in range(3):  # expect-finding
        try:
            conn.execute("INSERT INTO order_lines (order_id, sku, qty) VALUES (%s, %s, %s)", (order_id, sku, qty))
            conn.commit()
            return
        except errors.ForeignKeyViolation:
            conn.rollback()
            time.sleep(1)
