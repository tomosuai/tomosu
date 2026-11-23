export async function page(pool, n) {
  const res = await pool.query("SELECT id, email FROM users ORDER BY id LIMIT 100 OFFSET $1", [n * 100]);
  return res.rows;
}
