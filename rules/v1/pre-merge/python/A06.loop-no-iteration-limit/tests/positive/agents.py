from autogen import AssistantAgent, UserProxyAgent
from langchain.agents import AgentExecutor


def build_executor(agent, tools):
    return AgentExecutor(agent=agent, tools=tools, max_iterations=None)  # expect-finding


def build_team(llm_config):
    assistant = AssistantAgent("assistant", llm_config=llm_config)
    user = UserProxyAgent("user", human_input_mode="NEVER", code_execution_config=False)  # expect-finding
    return assistant, user
