async function loadUser(pool, id) {
  const client = await pool.connect();
  try {
    const res = await client.query("SELECT name FROM users WHERE id = $1", [id]);
    return res.rows[0];
  } finally {
    client.release();
  }
}

module.exports = { loadUser };
