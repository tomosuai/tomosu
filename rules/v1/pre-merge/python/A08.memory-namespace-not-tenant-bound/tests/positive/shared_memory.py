# One memory for the whole process, used from request handlers.
from fastapi import FastAPI
from langchain.chains import ConversationChain, LLMChain
from langchain.memory import ConversationBufferMemory
from langchain_openai import ChatOpenAI

app = FastAPI()
llm = ChatOpenAI(model="gpt-4o-mini", timeout=30)
memory = ConversationBufferMemory(return_messages=True)
chat_chain = ConversationChain(llm=llm)
support_chain = LLMChain(llm=llm, prompt=PROMPT, memory=memory)


@app.post("/chat")
def chat(message: str):
    history = memory.load_memory_variables({})  # expect-finding
    reply = llm.invoke(message)
    memory.save_context({"input": message}, {"output": reply.content})  # expect-finding
    return {"reply": reply.content, "history": history}


@app.post("/smalltalk")
def smalltalk(message: str):
    return chat_chain.predict(input=message)  # expect-finding


@app.post("/support")
async def support(message: str):
    return await support_chain.arun(message)  # expect-finding
