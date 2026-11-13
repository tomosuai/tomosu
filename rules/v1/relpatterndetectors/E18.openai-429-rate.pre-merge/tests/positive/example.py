import openai
from openai import OpenAI

client = OpenAI()


def summarize(text):
    for attempt in range(5):  # expect-finding
        try:
            r = client.chat.completions.create(model="m", messages=[{"role": "user", "content": text}])
            return r.choices[0].message.content
        except openai.RateLimitError:
            continue
