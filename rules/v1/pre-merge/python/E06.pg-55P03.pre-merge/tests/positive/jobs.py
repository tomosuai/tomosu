def claim(conn):
    return conn.execute("SELECT id FROM jobs WHERE state = 'new' FOR UPDATE NOWAIT").fetchall()  # expect-finding
