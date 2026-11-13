def load_user(pool, user_id):
    conn = pool.getconn()  # expect-finding
    cur = conn.cursor()
    cur.execute("SELECT name FROM users WHERE id = %s", (user_id,))
    row = cur.fetchone()
    if row is None:
        return None
    pool.putconn(conn)
    conn.close()
    return row[0]
