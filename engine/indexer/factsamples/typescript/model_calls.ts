import OpenAI from "openai";

const client = new OpenAI({ timeout: 30_000, maxRetries: 2 });

export async function embedAll(texts: string[]): Promise<number[][]> {
  const out: number[][] = [];
  for (const t of texts) {
    const r = await client.embeddings.create({ model: "text-embedding-3-small", input: t });
    out.push(r.data[0].embedding);
  }
  return out;
}

export async function answer(question: string): Promise<string> {
  const r = await client.chat.completions.create({
    model: "gpt-4o-mini",
    max_tokens: 400,
    messages: [{ role: "user", content: question }],
  });
  return r.choices[0].message.content ?? "";
}
