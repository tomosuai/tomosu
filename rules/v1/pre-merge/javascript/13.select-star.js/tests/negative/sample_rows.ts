import { Pool } from "pg";

// Describing a table to a model: show a couple of complete rows.
export async function sampleRows(pool: Pool, table: string) {
  const res = await pool.query(`SELECT * FROM "${table}" LIMIT 3`);
  return res.rows;
}
