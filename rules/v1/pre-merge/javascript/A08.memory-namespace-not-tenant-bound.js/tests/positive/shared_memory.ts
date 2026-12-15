// One memory for the whole server, used from request handlers.
import express from "express";
import { BufferMemory } from "langchain/memory";
import { ChatOpenAI } from "@langchain/openai";

const app = express();
const llm = new ChatOpenAI({ model: "gpt-4o-mini", timeout: 30000 });
const memory = new BufferMemory({ returnMessages: true });

app.post("/chat", async (req, res) => {
  const vars = await memory.loadMemoryVariables({}); // expect-finding
  const reply = await llm.invoke(req.body.message);
  await memory.saveContext({ input: req.body.message }, { output: reply.content }); // expect-finding
  res.json({ reply: reply.content, history: vars });
});
