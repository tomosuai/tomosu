def load_user(pool, user_id):
    conn = pool.getconn()
    try:
        cur = conn.cursor()
        cur.execute("SELECT name FROM users WHERE id = %s", (user_id,))
        return cur.fetchone()
    finally:
        conn.close()


def ping(pool):
    with pool.connect() as conn:
        return conn.execute("SELECT 1")
