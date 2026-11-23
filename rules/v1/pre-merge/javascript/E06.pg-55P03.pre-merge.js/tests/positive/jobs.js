export async function claim(client) {
  const res = await client.query("SELECT id FROM jobs WHERE state = 'new' FOR UPDATE NOWAIT"); // expect-finding
  return res.rows;
}
