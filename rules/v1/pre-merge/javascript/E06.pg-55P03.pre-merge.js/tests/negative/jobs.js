export async function claim(client) {
  try {
    const res = await client.query("SELECT id FROM jobs WHERE state = 'new' FOR UPDATE NOWAIT");
    return res.rows;
  } catch (err) {
    if (err.code === "55P03") return [];
    throw err;
  }
}
