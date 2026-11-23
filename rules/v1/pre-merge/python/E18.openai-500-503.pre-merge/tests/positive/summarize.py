from openai import OpenAI

client = OpenAI(timeout=30, max_retries=0)


def summarize(text):
    return client.chat.completions.create(model="gpt-4o-mini", max_tokens=300, messages=[{"role": "user", "content": text}])  # expect-finding
