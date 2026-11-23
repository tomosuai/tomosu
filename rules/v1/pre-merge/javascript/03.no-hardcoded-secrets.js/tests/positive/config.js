import OpenAI from "openai";
import pg from "pg";

const openai = new OpenAI({ apiKey: "sk-proj-4f9Qx2LmT7vB1nR8sK3dW6yZ0aH5jP2c" }); // expect-finding
const pool = new pg.Pool({ connectionString: "postgresql://app:Tr7!kq92xWz@db.internal:5432/shop" }); // expect-finding
