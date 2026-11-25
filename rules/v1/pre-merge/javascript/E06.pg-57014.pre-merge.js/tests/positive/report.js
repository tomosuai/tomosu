export async function monthlyTotals(pool) {
  for (let attempt = 0; attempt < 5; attempt++) { // expect-finding
    try {
      const { rows } = await pool.query("SELECT customer_id, sum(amount) FROM payments GROUP BY customer_id");
      return rows;
    } catch (err) {
      if (err.code === "57014") continue;
      throw err;
    }
  }
  return [];
}
