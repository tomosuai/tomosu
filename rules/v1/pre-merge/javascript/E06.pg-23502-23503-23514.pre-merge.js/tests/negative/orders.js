export class InvalidOrder extends Error {}

export async function saveLine(pool, orderId, sku, qty) {
  for (let attempt = 0; attempt < 3; attempt++) {
    try {
      await pool.query("INSERT INTO order_lines (order_id, sku, qty) VALUES ($1, $2, $3)", [orderId, sku, qty]);
      return;
    } catch (err) {
      if (err.code === "23503") throw new InvalidOrder(orderId);
      if (err.code === "40001") continue;
      throw err;
    }
  }
}
