import OpenAI from "openai";
import pg from "pg";

const openai = new OpenAI({ apiKey: process.env.OPENAI_API_KEY });
const pool = new pg.Pool({ connectionString: process.env.DATABASE_URL });
const local = new pg.Pool({ connectionString: "postgresql://app:changeme@localhost:5432/shop" });
