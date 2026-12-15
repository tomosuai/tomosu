# A LlamaIndex chat engine keeps its own chat history: built once, it is one
# conversation for every caller.
from flask import Flask, request
from llama_index.core import SimpleDirectoryReader, VectorStoreIndex
from llama_index.core.memory import ChatMemoryBuffer

app = Flask(__name__)
index = VectorStoreIndex.from_documents(SimpleDirectoryReader("docs").load_data())
chat_engine = index.as_chat_engine(chat_mode="context")
buffer = ChatMemoryBuffer.from_defaults(token_limit=3000)


@app.post("/docs/chat")
def docs_chat():
    answer = chat_engine.chat(request.json["q"])  # expect-finding
    return str(answer)


@app.post("/docs/reset")
def docs_reset():
    buffer.reset()  # expect-finding
    return "ok"
