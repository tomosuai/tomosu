import OpenAI from "openai";

const client = new OpenAI();

export async function summarize(text) {
  for (let attempt = 0; attempt < 5; attempt++) { // expect-finding
    try {
      return await client.chat.completions.create({
        model: "gpt-4o-mini",
        messages: [{ role: "user", content: text }],
      });
    } catch (err) {
      console.warn("openai attempt failed", attempt);
    }
  }
  throw new Error("summarize failed");
}
