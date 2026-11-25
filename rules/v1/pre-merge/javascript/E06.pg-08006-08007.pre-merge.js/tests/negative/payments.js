export async function recordPayment(pool, requestId, orderId, amount) {
  for (let attempt = 0; attempt < 3; attempt++) {
    const client = await pool.connect();
    try {
      await client.query("BEGIN");
      await client.query(
        "INSERT INTO payments (request_id, order_id, amount) VALUES ($1, $2, $3) ON CONFLICT (request_id) DO NOTHING",
        [requestId, orderId, amount],
      );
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
