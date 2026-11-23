export async function page(pool, n) {
  const res = await pool.query("SELECT id, email FROM users LIMIT 100 OFFSET $1", [n * 100]); // expect-finding
  return res.rows;
}
