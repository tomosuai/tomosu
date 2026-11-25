export async function register(pool, email, name) {
  try {
    await pool.query("INSERT INTO accounts (email, name) VALUES ($1, $2)", [email, name]);
  } catch (err) { // expect-finding
    if (err.code === "23505") {
      return { email };
    }
    throw err;
  }
  return { email };
}
