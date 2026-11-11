def load(cur, oid):
    cur.execute("SELECT * FROM orders WHERE id = %s", (oid,))  # expect-finding
    return cur.fetchone()


QUERY = "select distinct *   from customers"  # expect-finding

REPORT = (
    "SELECT * FROM invoices "  # expect-finding
    "WHERE paid = false"
)
