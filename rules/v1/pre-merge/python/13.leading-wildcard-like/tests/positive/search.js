export async function searchProducts(db, q) {
  const res = await db.query("SELECT id, name FROM products WHERE name ILIKE '%' || $1", [q]); // expect-finding
  return res.rows;
}
