import psycopg


def save(conn, row):
    try:
        conn.execute("INSERT INTO events VALUES (%s)", (row,))
        conn.commit()
    except psycopg.IntegrityError:  # expect-finding
        return False
    return True
