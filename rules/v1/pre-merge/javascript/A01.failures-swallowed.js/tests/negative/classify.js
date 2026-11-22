import OpenAI from "openai";

const client = new OpenAI({ timeout: 30000 });

export async function classify(text) {
  let label = "unknown";
  try {
    const reply = await client.chat.completions.create({ model: "gpt-4o", messages: [{ role: "user", content: text }], max_tokens: 5 });
    label = reply.choices[0].message.content;
  } catch (err) {
    console.error("classification failed", err);
  }
  return label;
}
