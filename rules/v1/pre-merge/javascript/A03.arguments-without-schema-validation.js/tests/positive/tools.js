import OpenAI from "openai";

export function runTool(reply) {
  const call = reply.choices[0].message.tool_calls[0];
  const args = JSON.parse(call.function.arguments); // expect-finding
  return lookupOrder(args.order_id);
}

function lookupOrder(id) {
  return { id };
}
