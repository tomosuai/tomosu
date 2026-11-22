def channel_breakdown(cur, site_id):
    # LIKE '%...' only labels rows in the projection and ranks them; the WHERE filter is an equality.
    cur.execute(
        "SELECT CASE WHEN medium LIKE '%cpc%' OR medium LIKE '%ppc%' THEN 'paid' ELSE 'organic' END AS channel, "
        "count(*) FROM visits WHERE site_id = %s GROUP BY 1",
        (site_id,),
    )
    return cur.fetchall()


def ranked_products(cur, category):
    cur.execute(
        "SELECT id, name FROM products WHERE category = %s "
        "ORDER BY CASE WHEN name LIKE '%refurbished%' THEN 1 ELSE 0 END, name",
        (category,),
    )
    return cur.fetchall()
