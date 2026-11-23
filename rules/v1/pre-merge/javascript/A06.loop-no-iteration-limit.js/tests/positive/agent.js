import { AgentExecutor } from "langchain/agents";

export function buildExecutor(agent, tools) {
  return new AgentExecutor({ agent, tools, maxIterations: Infinity }); // expect-finding
}
