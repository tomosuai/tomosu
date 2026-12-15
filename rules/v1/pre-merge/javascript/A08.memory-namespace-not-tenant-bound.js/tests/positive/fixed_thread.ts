// A LangGraph agent whose checkpoint thread is the same for every caller.
import express from "express";
import { MemorySaver } from "@langchain/langgraph";
import { createReactAgent } from "@langchain/langgraph/prebuilt";
import { ChatOpenAI } from "@langchain/openai";

const app = express();
const agent = createReactAgent({ llm: new ChatOpenAI({ timeout: 30000 }), tools: [], checkpointSaver: new MemorySaver() });

app.post("/agent", async (req, res) => {
  const out = await agent.invoke({ messages: [{ role: "user", content: req.body.q }] }, { configurable: { thread_id: "main" } }); // expect-finding
  res.json(out.messages.at(-1));
});
