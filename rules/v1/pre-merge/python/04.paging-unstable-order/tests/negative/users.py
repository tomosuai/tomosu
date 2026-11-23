def page(conn, n):
    return conn.execute("SELECT id, email FROM users ORDER BY id LIMIT 100 OFFSET %s", (n * 100,)).fetchall()


def first(conn):
    return conn.execute("SELECT id FROM users LIMIT 1").fetchone()
