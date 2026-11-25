export class ReportTooSlow extends Error {}

export async function monthlyTotals(pool) {
  for (let attempt = 0; attempt < 3; attempt++) {
    try {
      const { rows } = await pool.query("SELECT customer_id, sum(amount) FROM payments GROUP BY customer_id");
      return rows;
    } catch (err) {
      if (err.code === "57014") throw new ReportTooSlow();
      if (err.code === "40001") continue;
      throw err;
    }
  }
  return [];
}
