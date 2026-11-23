from langchain.chat_models import ChatOpenAI
from openai import OpenAI

client = OpenAI(timeout=60.0, max_retries=2)


class Summarizer:
    def __init__(self):
        self.llm = ChatOpenAI(model="gpt-4o", temperature=0, request_timeout=60)

    def summarize(self, text):
        return self.llm.predict(f"Summarize: {text}")


def answer(question):
    reply = client.chat.completions.create(model="gpt-4o", messages=[{"role": "user", "content": question}])
    return reply.choices[0].message.content


def answer_fast(question):
    plain = OpenAI()
    return plain.chat.completions.create(model="gpt-4o", messages=[], timeout=10)


def answer_with(llm, question):
    # The client was built elsewhere; its settings are not visible here.
    return llm.predict(question)


from llama_index import VectorStoreIndex


def search(docs, question):
    # The engine inherits its model settings from the index's service
    # context, so the factory call is not where a timeout would go.
    engine = VectorStoreIndex.from_documents(docs).as_query_engine(similarity_top_k=3)
    return engine.query(question)


bare = OpenAI()


def embed(text, **kwargs):
    # A timeout may arrive in kwargs.
    return bare.embeddings.create(input=[text], model="text-embedding-3-small", **kwargs)


from crewai import Crew


def analyse(agents, tasks):
    # An agent run, bounded per agent (max_execution_time), not per call.
    crew = Crew(agents=agents, tasks=tasks)
    return crew.kickoff()


from langchain.chains import LLMChain


class Condenser:
    def __init__(self, llm, prompt):
        self.llm = llm
        self.prompt = prompt

    def condense(self, notes):
        # The chain wraps a model it was handed; its timeout is set where that model is made.
        chain = LLMChain(llm=self.llm, prompt=self.prompt)
        return chain.predict(notes=notes)

    def pick(self, schema, messages):
        shaped = self.llm.with_structured_output(schema)
        return shaped.invoke(messages)
