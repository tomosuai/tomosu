export async function readBalance(pool, account) {
  // A retry loop: the query runs once when it succeeds, not once per row.
  for (let attempt = 0; attempt < 3; attempt++) {
    try {
      const { rows } = await pool.query("SELECT balance FROM accounts WHERE id = $1", [account]);
      return rows[0];
    } catch (err) {
      if (err.code !== "40001") throw err;
    }
  }
  return null;
}
