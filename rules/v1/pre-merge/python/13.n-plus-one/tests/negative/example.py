# allow-finding: 13.select-star (this example is clean for its own rule; the code also has this other problem)
def order_lines(cur, order_ids):
    cur.execute("SELECT * FROM order_lines WHERE order_id = ANY(%s)", (list(order_ids),))
    return cur.fetchall()


def save(cur, rows):
    for row in rows:
        cur.execute("INSERT INTO audit (msg) VALUES (%s)", (row,))


def labels(items, lookup):
    return [lookup.get(i) for i in items]


def active_realms():
    # The loop's iterable runs once; it is not a per-row query.
    for realm in Realm.objects.filter(deactivated=False):
        yield realm.name
    return [s.name for s in Stream.objects.filter(realm=1)]


def backfill(model, bounds):
    # Batched writes, not reads; Django querysets are lazy until used.
    for lower, upper in bounds:
        model.objects.filter(id__range=(lower, upper)).update(flag=True)
        pending = model.objects.filter(id__gt=upper)


def read_in_pages(conn, account, page_size=500):
    # Each pass reads the next window; the number of queries grows with
    # rows / page_size, not with rows.
    last_id = 0
    while True:
        batch = conn.execute(
            "SELECT id, amount FROM ledger WHERE account = ? AND id > ? ORDER BY id LIMIT ?",
            (account, last_id, page_size),
        ).fetchall()
        if not batch:
            return
        last_id = batch[-1][0]
        yield batch
