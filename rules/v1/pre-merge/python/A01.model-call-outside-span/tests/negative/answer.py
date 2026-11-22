from openai import OpenAI
from opentelemetry import trace

tracer = trace.get_tracer(__name__)
client = OpenAI(timeout=30)


def answer(question):
    with tracer.start_as_current_span("llm.chat") as span:
        span.set_attribute("gen_ai.request.model", "gpt-4o-mini")
        return client.chat.completions.create(model="gpt-4o-mini", messages=[{"role": "user", "content": question}])


@tracer.start_as_current_span("summarize")
def summarize(text):
    return client.chat.completions.create(model="gpt-4o-mini", messages=[{"role": "user", "content": text}])
