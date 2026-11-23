def load(cur, oid):
    cur.execute("SELECT id, total, status FROM orders WHERE id = %s", (oid,))
    return cur.fetchone()


def count(cur):
    cur.execute("SELECT count(*) FROM orders")
    return cur.fetchone()[0]


HELP = "select * to choose all items"


def has_table(conn, name):
    conn.execute(f"SELECT * FROM {name} LIMIT 0").fetchall()
    return True


def latest(cur):
    cur.execute("SELECT * FROM (SELECT o.id, o.total, o.placed_at FROM orders o ORDER BY o.placed_at DESC LIMIT 20) recent ORDER BY id")
    return cur.fetchall()


# Example queries shown to a model as text, never run here.
SQL_EXAMPLES = [
    {"request": "records from yesterday", "response": "SELECT * FROM records WHERE day = CURRENT_DATE - 1"},
]
