// A chain built per request has its own memory.
const express = require("express");
const { ConversationChain } = require("langchain/chains");
const { ChatOpenAI } = require("@langchain/openai");

const app = express();
const llm = new ChatOpenAI({ timeout: 30000 });

app.post("/smalltalk", async (req, res) => {
  const chain = new ConversationChain({ llm });
  res.json(await chain.call({ input: req.body.message }));
});
