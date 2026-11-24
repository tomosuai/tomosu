import { Pool } from "pg";

export async function addMember(pool: Pool, teamId: string, userId: string): Promise<boolean> {
  try {
    await pool.query("INSERT INTO members (team_id, user_id) VALUES ($1, $2)", [teamId, userId]);
  } catch (err: any) { // expect-finding
    if (err.code === "23505") {
      return true;
    }
    throw err;
  }
  return true;
}
