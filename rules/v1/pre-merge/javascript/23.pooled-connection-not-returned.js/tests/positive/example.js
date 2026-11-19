async function loadUser(pool, id) {
  const client = await pool.connect(); // expect-finding
  const res = await client.query("SELECT name FROM users WHERE id = $1", [id]);
  client.release();
  return res.rows[0];
}

module.exports = { loadUser };
