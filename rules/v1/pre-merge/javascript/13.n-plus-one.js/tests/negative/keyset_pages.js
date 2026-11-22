// Keyset pagination: each pass reads the next page for the whole id set.
export async function eventsFor(db, userIds) {
  const out = [];
  let lastId = 0;
  for (;;) {
    const rows = await db.query(
      "SELECT id, kind FROM events WHERE user_id = ANY($1) AND id > $2 ORDER BY id LIMIT $3",
      [userIds, lastId, 500],
    );
    if (rows.length === 0) break;
    out.push(...rows);
    lastId = rows[rows.length - 1].id;
  }
  return out;
}
