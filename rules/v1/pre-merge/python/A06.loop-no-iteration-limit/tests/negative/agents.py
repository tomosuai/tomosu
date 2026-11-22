from autogen import AssistantAgent, UserProxyAgent
from langchain.agents import AgentExecutor


def build_executor(agent, tools):
    return AgentExecutor(agent=agent, tools=tools, max_iterations=10)


def build_team(llm_config):
    assistant = AssistantAgent("assistant", llm_config=llm_config)
    user = UserProxyAgent("user", human_input_mode="NEVER", max_consecutive_auto_reply=5, code_execution_config=False)
    return assistant, user
