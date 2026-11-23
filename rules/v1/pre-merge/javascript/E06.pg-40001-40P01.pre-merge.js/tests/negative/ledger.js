export async function transfer(pool, src, dst, amount) {
  for (let attempt = 0; attempt < 5; attempt++) {
    const client = await pool.connect();
    try {
      await client.query("BEGIN ISOLATION LEVEL SERIALIZABLE");
      await client.query("UPDATE accounts SET balance = balance - $1 WHERE id = $2", [amount, src]);
      await client.query("UPDATE accounts SET balance = balance + $1 WHERE id = $2", [amount, dst]);
      await client.query("COMMIT");
      return;
    } catch (err) {
      await client.query("ROLLBACK");
      if (err.code !== "40001" && err.code !== "40P01") throw err;
    } finally {
      client.release();
    }
  }
  throw new Error("transfer kept conflicting");
}
