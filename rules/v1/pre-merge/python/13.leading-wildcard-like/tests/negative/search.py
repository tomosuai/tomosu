def search_products(cur, q):
    cur.execute("SELECT id, name FROM products WHERE name LIKE %s || '%%'", (q,))
    return cur.fetchall()
