# allow-finding: 11.rate-limiting-middleware (this example is clean for its own rule; the code also has this other problem)
# A chat engine built per request, with memory for this session only.
from flask import Flask, request, session
from llama_index.core import SimpleDirectoryReader, VectorStoreIndex
from llama_index.core.memory import ChatMemoryBuffer
from llama_index.core.storage.chat_store import SimpleChatStore

app = Flask(__name__)
index = VectorStoreIndex.from_documents(SimpleDirectoryReader("docs").load_data())
chat_store = SimpleChatStore()


@app.post("/docs/chat")
def docs_chat():
    memory = ChatMemoryBuffer.from_defaults(token_limit=3000, chat_store=chat_store, chat_store_key=session["user_id"])
    engine = index.as_chat_engine(chat_mode="context", memory=memory)
    return str(engine.chat(request.json["q"]))
