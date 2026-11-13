def load(cur, oid):
    cur.execute("SELECT id, total, status FROM orders WHERE id = %s", (oid,))
    return cur.fetchone()


def count(cur):
    cur.execute("SELECT count(*) FROM orders")
    return cur.fetchone()[0]


HELP = "select * to choose all items"
