from openai import OpenAI

client = OpenAI(timeout=30)


def calculate(question):  # expect-finding
    reply = client.chat.completions.create(model="gpt-4o", messages=[{"role": "user", "content": question}], max_tokens=200)
    expression = reply.choices[0].message.content
    return eval(expression)
