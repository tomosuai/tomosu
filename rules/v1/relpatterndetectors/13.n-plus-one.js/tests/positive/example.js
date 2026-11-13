export async function withOwners(db, orders) {
  for (const order of orders) {
    order.owner = await db.query("SELECT name FROM users WHERE id = $1", [order.userId]); // expect-finding
  }
  return orders;
}
