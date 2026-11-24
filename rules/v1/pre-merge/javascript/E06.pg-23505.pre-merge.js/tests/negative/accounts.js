export class Conflict extends Error {}

export async function register(pool, email, name) {
  try {
    await pool.query("INSERT INTO accounts (email, name) VALUES ($1, $2)", [email, name]);
  } catch (err) {
    if (err.code === "23505") {
      const { rows } = await pool.query("SELECT name FROM accounts WHERE email = $1", [email]);
      if (rows[0].name !== name) throw new Conflict(email);
      return { email };
    }
    throw err;
  }
  return { email };
}

export async function claim(pool, email) {
  try {
    await pool.query("INSERT INTO accounts (email) VALUES ($1)", [email]);
  } catch (err) {
    if (err.code === "23505") throw new Conflict(email);
    throw err;
  }
  return { email };
}
