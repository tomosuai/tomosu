import express from "express";
import { Pool } from "pg";

const app = express();
const pool = new Pool({ connectionString: process.env.DATABASE_URL });

app.get("/orders", async (req, res) => {
  const { rows } = await pool.query("SELECT id FROM orders WHERE user_id = $1", [req.query.user]);
  res.json(rows);
});

export default app;
