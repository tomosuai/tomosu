import time

import openai

client = openai.OpenAI(timeout=30)


def summarize(text):
    while True:  # expect-finding
        try:
            return client.chat.completions.create(model="gpt-4o-mini", messages=[{"role": "user", "content": text}])
        except openai.RateLimitError:
            time.sleep(5)
