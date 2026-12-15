// A ConversationChain makes its own memory when given none: built once, it is
// one conversation for every caller.
const express = require("express");
const { ConversationChain } = require("langchain/chains");
const { ChatOpenAI } = require("@langchain/openai");

const app = express();
const chain = new ConversationChain({ llm: new ChatOpenAI({ timeout: 30000 }) });

app.post("/smalltalk", async (req, res) => {
  const out = await chain.call({ input: req.body.message }); // expect-finding
  res.json(out);
});
