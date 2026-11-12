export async function allOrders(db) {
  return db.query("SELECT * FROM orders WHERE status = $1", ["open"]); // expect-finding
}
