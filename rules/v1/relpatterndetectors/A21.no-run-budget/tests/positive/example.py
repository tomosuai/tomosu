from openai import OpenAI

client = OpenAI()


def run(task, tools):
    messages = [{"role": "user", "content": task}]
    while True:
        reply = client.chat.completions.create(model="gpt-4o", messages=messages, tools=tools, max_tokens=500)  # expect-finding
        messages.append(reply.choices[0].message)
        for call in reply.choices[0].message.tool_calls or []:
            messages.append(execute(call))


def execute(call):
    return {"role": "tool", "content": "ok"}
