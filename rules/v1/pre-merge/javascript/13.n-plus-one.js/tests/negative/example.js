export async function withOwners(db, orders) {
  const ids = orders.map((o) => o.userId);
  const owners = await db.query("SELECT id, name FROM users WHERE id = ANY($1)", [ids]);
  const byId = new Map(owners.rows.map((r) => [r.id, r.name]));
  for (const order of orders) {
    order.owner = byId.get(order.userId);
  }
  return orders;
}

export async function insertEach(db, rows) {
  for (const row of rows) {
    await db.query("INSERT INTO audit (payload) VALUES ($1)", [row]);
  }
}
