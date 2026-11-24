export async function recordPayment(pool, orderId, amount) {
  for (;;) { // expect-finding
    const client = await pool.connect();
    try {
      await client.query("BEGIN");
      await client.query("INSERT INTO payments (order_id, amount) VALUES ($1, $2)", [orderId, amount]);
      await client.query("COMMIT");
      return;
    } catch (err) {
      if (err.code === "ECONNRESET" || err.code === "08006") continue;
      throw err;
    } finally {
      client.release();
    }
  }
}
