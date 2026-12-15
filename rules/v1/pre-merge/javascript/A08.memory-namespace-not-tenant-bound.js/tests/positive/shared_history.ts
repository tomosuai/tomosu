// A module-level message array that every request pushes to.
import OpenAI from "openai";
import express from "express";

const app = express();
const client = new OpenAI({ timeout: 30000 });
const history: { role: "user" | "assistant"; content: string }[] = [];

app.post("/ask", async (req, res) => {
  history.push({ role: "user", content: req.body.q });
  const resp = await client.chat.completions.create({ model: "gpt-4o-mini", messages: history }); // expect-finding
  history.push({ role: "assistant", content: resp.choices[0].message.content ?? "" });
  res.send(resp.choices[0].message.content);
});
