from openai import OpenAI
from opentelemetry import trace

tracer = trace.get_tracer(__name__)
client = OpenAI(timeout=30)


def answer(question):
    with tracer.start_as_current_span("retrieve"):
        docs = search(question)
    return client.chat.completions.create(model="gpt-4o-mini", messages=[{"role": "user", "content": question + docs}])  # expect-finding
