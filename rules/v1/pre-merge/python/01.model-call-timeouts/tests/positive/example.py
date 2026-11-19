from langchain.chat_models import ChatOpenAI
from openai import OpenAI

client = OpenAI()


class Summarizer:
    def __init__(self):
        self.llm = ChatOpenAI(model="gpt-4o", temperature=0)

    def summarize(self, text):
        return self.llm.predict(f"Summarize: {text}")  # expect-finding


def answer(question):
    reply = client.chat.completions.create(model="gpt-4o", messages=[{"role": "user", "content": question}])  # expect-finding
    return reply.choices[0].message.content
