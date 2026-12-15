# allow-finding: 11.rate-limiting-middleware (this example is clean for its own rule; the code also has this other problem)
# The thread id comes from the caller, and fixed values are only used outside requests.
from fastapi import FastAPI
from langgraph.checkpoint.memory import MemorySaver
from langgraph.prebuilt import create_react_agent
from openai import OpenAI

app = FastAPI()
agent = create_react_agent(MODEL, TOOLS, checkpointer=MemorySaver())
client = OpenAI(timeout=30)
SYSTEM = [{"role": "system", "content": "Answer briefly."}]


@app.post("/agent/{user_id}")
async def run_agent(user_id: str, message: str):
    config = {"configurable": {"thread_id": f"user-{user_id}"}}
    return await agent.ainvoke({"messages": [("user", message)]}, config)


@app.post("/agent2/{user_id}")
def run_agent2(user_id: str, message: str):
    return agent.invoke({"messages": [("user", message)]}, {"configurable": {"thread_id": user_id}})


@app.post("/ask")
def ask(q: str):
    messages = SYSTEM + [{"role": "user", "content": q}]
    return client.chat.completions.create(model="gpt-4o-mini", messages=messages)


def main():
    # A command-line session: one user, so one thread is right.
    print(agent.invoke({"messages": [("user", "hi")]}, {"configurable": {"thread_id": "cli"}}))
