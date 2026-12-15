// Memory and threads per conversation, keyed by the caller.
import express from "express";
import OpenAI from "openai";
import { BufferMemory } from "langchain/memory";
import { MemorySaver } from "@langchain/langgraph";
import { createReactAgent } from "@langchain/langgraph/prebuilt";
import { ChatOpenAI } from "@langchain/openai";

const app = express();
const client = new OpenAI({ timeout: 30000 });
const agent = createReactAgent({ llm: new ChatOpenAI({ timeout: 30000 }), tools: [], checkpointSaver: new MemorySaver() });
const SYSTEM = [{ role: "system" as const, content: "Answer briefly." }];

app.post("/chat", async (req, res) => {
  const memory = new BufferMemory({ returnMessages: true });
  await memory.saveContext({ input: req.body.message }, { output: "ok" });
  res.json(await memory.loadMemoryVariables({}));
});

app.post("/agent", async (req, res) => {
  const out = await agent.invoke({ messages: [{ role: "user", content: req.body.q }] }, { configurable: { thread_id: req.user.id } });
  res.json(out.messages.at(-1));
});

app.post("/agent2", async (req, res) => {
  const out = await agent.invoke({ messages: [] }, { configurable: { thread_id: `user-${req.user.id}` } });
  res.json(out);
});

app.post("/ask", async (req, res) => {
  const messages = [...SYSTEM, { role: "user" as const, content: req.body.q }];
  res.json(await client.chat.completions.create({ model: "gpt-4o-mini", messages }));
});
