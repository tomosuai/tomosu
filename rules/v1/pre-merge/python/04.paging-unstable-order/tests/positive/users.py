def page(conn, n):
    return conn.execute("SELECT id, email FROM users LIMIT 100 OFFSET %s", (n * 100,)).fetchall()  # expect-finding
