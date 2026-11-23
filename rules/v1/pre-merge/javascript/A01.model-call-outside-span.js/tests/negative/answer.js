import OpenAI from "openai";
import { trace } from "@opentelemetry/api";

const tracer = trace.getTracer("app");
const openai = new OpenAI({ timeout: 30000 });

export async function answer(question) {
  return tracer.startActiveSpan("llm.chat", async (span) => {
    const res = await openai.chat.completions.create({ model: "gpt-4o-mini", messages: [{ role: "user", content: question }] });
    span.end();
    return res;
  });
}
