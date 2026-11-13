import express from "express";
import { Pool } from "pg";

const app = express();
const pool = new Pool({ max: 10 });
app.get("/health", (req, res) => res.json({ ok: true }));

const server = app.listen(process.env.PORT || 3000);

process.on("SIGTERM", async () => {
  server.close();
  await pool.end();
  process.exit(0);
});
