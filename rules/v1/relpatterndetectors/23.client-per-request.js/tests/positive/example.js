import express from "express";
import { Pool } from "pg";

const app = express();

app.get("/orders", async (req, res) => {
  const pool = new Pool({ connectionString: process.env.DATABASE_URL }); // expect-finding
  const { rows } = await pool.query("SELECT id FROM orders WHERE user_id = $1", [req.query.user]);
  res.json(rows);
});

export default app;
