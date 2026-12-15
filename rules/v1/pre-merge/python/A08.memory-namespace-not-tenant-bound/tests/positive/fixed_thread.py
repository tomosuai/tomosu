# A LangGraph agent whose checkpoint thread is the same for every caller.
from fastapi import FastAPI
from langgraph.checkpoint.memory import MemorySaver
from langgraph.prebuilt import create_react_agent

app = FastAPI()
agent = create_react_agent(MODEL, TOOLS, checkpointer=MemorySaver())


@app.post("/agent")
async def run_agent(message: str):
    config = {"configurable": {"thread_id": "1"}}
    result = await agent.ainvoke({"messages": [("user", message)]}, {"configurable": {"thread_id": "default"}})  # expect-finding
    return result["messages"][-1].content


@app.get("/agent/state")
def agent_state():
    return agent.get_state(config={"configurable": {"thread_id": 42}})  # expect-finding
