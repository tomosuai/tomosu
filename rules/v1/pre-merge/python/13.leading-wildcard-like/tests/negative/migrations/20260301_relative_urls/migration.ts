import { Pool } from "pg";

export async function run(pool: Pool) {
  await pool.query("UPDATE assets SET url = replace(url, 'http://cdn.old', '') WHERE url LIKE '%cdn.old%'");
}
