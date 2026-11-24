import time

from psycopg import errors


class InvalidOrder(Exception):
    pass


def save_line(conn, order_id, sku, qty):
    for attempt in range(3):
        try:
            conn.execute("INSERT INTO order_lines (order_id, sku, qty) VALUES (%s, %s, %s)", (order_id, sku, qty))
            conn.commit()
            return
        except errors.ForeignKeyViolation as e:
            conn.rollback()
            raise InvalidOrder(order_id) from e
        except errors.SerializationFailure:
            conn.rollback()
            time.sleep(0.1 * 2 ** attempt)
