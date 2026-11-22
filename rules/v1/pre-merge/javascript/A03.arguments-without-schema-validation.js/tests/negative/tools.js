import OpenAI from "openai";

export function runTool(reply) {
  const call = reply.choices[0].message.tool_calls[0];
  let args;
  try {
    args = JSON.parse(call.function.arguments);
  } catch (err) {
    return { error: String(err) };
  }
  return lookupOrder(args.order_id);
}

function lookupOrder(id) {
  return { id };
}
