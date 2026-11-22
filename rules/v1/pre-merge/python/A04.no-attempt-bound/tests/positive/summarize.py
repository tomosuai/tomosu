from openai import OpenAI
from tenacity import retry, wait_exponential

client = OpenAI(timeout=30)


@retry(wait=wait_exponential(multiplier=1, max=30))
def summarize(text):  # expect-finding
    reply = client.chat.completions.create(model="gpt-4o", messages=[{"role": "user", "content": text}], max_tokens=200)
    return reply.choices[0].message.content
