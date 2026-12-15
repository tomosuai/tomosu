# allow-finding: 11.rate-limiting-middleware (this example is clean for its own rule; the code also has this other problem)
# Memory kept per conversation: built in the request, or looked up by session id.
from fastapi import Depends, FastAPI
from langchain.memory import ConversationBufferMemory
from langchain_core.chat_history import InMemoryChatMessageHistory
from langchain_core.runnables.history import RunnableWithMessageHistory
from langchain_openai import ChatOpenAI

app = FastAPI()
llm = ChatOpenAI(model="gpt-4o-mini", timeout=30)
_stores = {}


def get_session_history(session_id: str) -> InMemoryChatMessageHistory:
    if session_id not in _stores:
        _stores[session_id] = InMemoryChatMessageHistory()
    return _stores[session_id]


with_history = RunnableWithMessageHistory(llm, get_session_history)


@app.post("/chat")
def chat(message: str, user=Depends(current_user)):
    memory = ConversationBufferMemory(return_messages=True)
    memory.chat_memory.add_user_message(message)
    reply = llm.invoke(message)
    memory.save_context({"input": message}, {"output": reply.content})
    return reply.content


@app.post("/chat/v2")
def chat_v2(message: str, user=Depends(current_user)):
    return with_history.invoke({"input": message}, config={"configurable": {"session_id": user.session_id}})
