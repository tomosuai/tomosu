def transfer(conn, src, dst, amount):
    with conn.transaction():
        conn.execute("SET TRANSACTION ISOLATION LEVEL SERIALIZABLE")  # expect-finding
        conn.execute("UPDATE accounts SET balance = balance - %s WHERE id = %s", (amount, src))
        conn.execute("UPDATE accounts SET balance = balance + %s WHERE id = %s", (amount, dst))


async def reserve(pool, item):
    async with pool.acquire() as conn:
        async with conn.transaction(isolation="serializable"):  # expect-finding
            await conn.execute("UPDATE stock SET n = n - 1 WHERE item = $1", item)
