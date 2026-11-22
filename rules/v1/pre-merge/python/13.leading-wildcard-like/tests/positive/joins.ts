import { Pool } from "pg";

const pool = new Pool();

export async function ordersForDomain(domain: string) {
  const res = await pool.query(
    "SELECT o.id, CASE WHEN o.total > 100 THEN 'large' ELSE 'small' END AS size FROM orders o JOIN customers c ON c.id = o.customer_id AND c.email LIKE '%@' || $1", // expect-finding
    [domain],
  );
  return res.rows;
}
