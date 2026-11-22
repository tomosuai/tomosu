import OpenAI from "openai";

const client = new OpenAI({ timeout: 30000 });

export async function calculate(question) { // expect-finding
  const reply = await client.chat.completions.create({ model: "gpt-4o", messages: [{ role: "user", content: question }], max_tokens: 200 });
  return eval(reply.choices[0].message.content);
}
