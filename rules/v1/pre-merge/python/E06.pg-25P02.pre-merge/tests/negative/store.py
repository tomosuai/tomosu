import psycopg


def save(conn, row):
    try:
        conn.execute("INSERT INTO events VALUES (%s)", (row,))
        conn.commit()
    except psycopg.IntegrityError:
        conn.rollback()
        return False
    return True


def save_or_fail(conn, row):
    try:
        conn.execute("INSERT INTO events VALUES (%s)", (row,))
    except psycopg.Error:
        raise
