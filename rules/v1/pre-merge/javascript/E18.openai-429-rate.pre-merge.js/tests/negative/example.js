// allow-finding: 22.retrying-permanent-errors.js (this example is clean for its own rule; the code also has this other problem)
import OpenAI from "openai";

const client = new OpenAI({ maxRetries: 4 });

export async function summarize(text) {
  return client.chat.completions.create({
    model: "gpt-4o-mini",
    messages: [{ role: "user", content: text }],
  });
}

export async function summarizeWithPacing(text) {
  for (let attempt = 0; attempt < 5; attempt++) {
    try {
      return await client.chat.completions.create({
        model: "gpt-4o-mini",
        messages: [{ role: "user", content: text }],
      });
    } catch (err) {
      const retryAfter = Number(err?.headers?.["retry-after"]) || 2 ** attempt;
      await new Promise((r) => setTimeout(r, retryAfter * 1000));
    }
  }
  throw new Error("summarize failed");
}
