import express from "express";
import pg from "pg";

const { Client } = pg;
const { Pool: PgPool } = require("pg");

const app = express();

app.get("/reports/:id", async (req, res) => {
  const client = new Client({ connectionString: process.env.DATABASE_URL }); // expect-finding
  try {
    await client.connect();
    const { rows } = await client.query("SELECT * FROM reports WHERE id = $1", [req.params.id]);
    res.json(rows);
  } finally {
    await client.end();
  }
});

app.get("/totals", async (_req, res) => {
  const pool = new PgPool({ connectionString: process.env.DATABASE_URL }); // expect-finding
  const { rows } = await pool.query("SELECT count(*) FROM reports");
  res.json(rows[0]);
});

export default app;
