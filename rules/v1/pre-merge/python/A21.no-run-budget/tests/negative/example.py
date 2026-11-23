# allow-finding: 01.model-call-timeouts (this example is clean for its own rule; the code also has this other problem)
from openai import OpenAI

client = OpenAI()
MAX_STEPS = 10


def run(task, tools):
    messages = [{"role": "user", "content": task}]
    for _ in range(MAX_STEPS):
        reply = client.chat.completions.create(model="gpt-4o", messages=messages, tools=tools, max_tokens=500)
        if not reply.choices[0].message.tool_calls:
            return reply.choices[0].message.content
        messages.append(reply.choices[0].message)


def chat(messages):
    while True:
        reply = client.chat.completions.create(model="gpt-4o", messages=messages, max_tokens=500)
        if reply.choices[0].finish_reason == "stop":
            return reply
