import OpenAI from "openai";

const client = new OpenAI({ timeout: 30000 });

export async function embedAll(documents) {
  const vectors = [];
  for (const doc of documents) {
    const reply = await client.embeddings.create({ model: "text-embedding-3-small", input: doc }); // expect-finding
    vectors.push(reply.data[0].embedding);
  }
  return vectors;
}
