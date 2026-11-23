import OpenAI from "openai";

const openai = new OpenAI({ timeout: 30000 });

export async function summarize(text) {
  for (;;) { // expect-finding
    try {
      return await openai.chat.completions.create({ model: "gpt-4o-mini", messages: [{ role: "user", content: text }] });
    } catch (err) {
      if (err.status === 429) {
        await new Promise((r) => setTimeout(r, 1000));
        continue;
      }
      throw err;
    }
  }
}
