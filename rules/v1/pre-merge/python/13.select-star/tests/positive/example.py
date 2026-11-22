def load(cur, oid):
    cur.execute("SELECT * FROM orders WHERE id = %s", (oid,))  # expect-finding
    return cur.fetchone()


QUERY = "select distinct *   from customers"  # expect-finding

REPORT = (
    "SELECT * FROM invoices "  # expect-finding
    "WHERE paid = false"
)


def newest_per_kind(cur):
    cur.execute("SELECT * FROM (SELECT DISTINCT ON (kind) * FROM events ORDER BY kind, at DESC) e")  # expect-finding
    return cur.fetchall()
