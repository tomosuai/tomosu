export async function allOrders(db) {
  return db.query("SELECT id, status, total FROM orders WHERE status = $1", ["open"]);
}

export async function countOrders(db) {
  return db.query("SELECT count(*) FROM orders");
}
