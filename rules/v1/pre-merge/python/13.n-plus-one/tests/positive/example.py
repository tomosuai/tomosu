def order_lines(cur, order_ids):
    out = []
    for oid in order_ids:
        cur.execute("SELECT * FROM order_lines WHERE order_id = %s", (oid,))  # expect-finding
        out.extend(cur.fetchall())
    return out


def authors(posts):
    return [Author.objects.get(id=p.author_id) for p in posts]  # expect-finding


def owners(session, items):
    for item in items:
        owner = session.query(User).filter(User.id == item.owner_id).first()  # expect-finding
        yield item, owner


def latest_prices(cur, skus):
    for sku in skus:
        cur.execute("SELECT price FROM prices WHERE sku = %s ORDER BY at DESC LIMIT 1", (sku,))  # expect-finding
        yield sku, cur.fetchone()
