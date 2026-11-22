import OpenAI from "openai";

const client = new OpenAI({ timeout: 30000 });

export async function embedAll(documents) {
  const reply = await client.embeddings.create({ model: "text-embedding-3-small", input: documents });
  return reply.data.map((item) => item.embedding);
}
