import ast

from openai import OpenAI

client = OpenAI(timeout=30)


def calculate(question):
    reply = client.chat.completions.create(model="gpt-4o", messages=[{"role": "user", "content": question}], max_tokens=200)
    return ast.literal_eval(reply.choices[0].message.content)


def run_config(text):
    return eval(text)
