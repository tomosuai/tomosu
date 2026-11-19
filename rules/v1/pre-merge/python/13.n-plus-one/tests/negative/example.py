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
