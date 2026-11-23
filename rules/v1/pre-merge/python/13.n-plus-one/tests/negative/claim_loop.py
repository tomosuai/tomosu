def claim_next(conn, session_id):
    # A claim loop: each pass takes the next free row, it does not query per item.
    cursor = conn.cursor()
    while True:
        cursor.execute("SELECT id FROM jobs WHERE session_id = ? AND claimed = 0 LIMIT 1", (session_id,))
        row = cursor.fetchone()
        if row is None:
            return None
        if cursor.execute("UPDATE jobs SET claimed = 1 WHERE id = ? AND claimed = 0", (row[0],)).rowcount:
            return row[0]
