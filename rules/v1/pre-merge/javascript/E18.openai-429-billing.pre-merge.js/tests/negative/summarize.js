import OpenAI from "openai";

const openai = new OpenAI({ timeout: 30000 });

export async function summarize(text) {
  for (let attempt = 0; attempt < 5; attempt++) {
    try {
      return await openai.chat.completions.create({ model: "gpt-4o-mini", messages: [{ role: "user", content: text }] });
    } catch (err) {
      if (err.status === 429 && err.code !== "insufficient_quota") {
        await new Promise((r) => setTimeout(r, 1000 * 2 ** attempt));
        continue;
      }
      throw err;
    }
  }
  throw new Error("still rate limited");
}
