import OpenAI from "openai";
import { trace } from "@opentelemetry/api";

const tracer = trace.getTracer("app");
const openai = new OpenAI({ timeout: 30000 });

export async function answer(question) {
  const docs = await tracer.startActiveSpan("retrieve", async (span) => {
    const found = await search(question);
    span.end();
    return found;
  });
  return openai.chat.completions.create({ model: "gpt-4o-mini", messages: [{ role: "user", content: question + docs }] }); // expect-finding
}
