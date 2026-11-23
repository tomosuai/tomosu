import time

import openai

client = openai.OpenAI(timeout=30)


def summarize(text):
    for attempt in range(5):
        try:
            return client.chat.completions.create(model="gpt-4o-mini", messages=[{"role": "user", "content": text}])
        except openai.RateLimitError as err:
            if getattr(err, "code", None) == "insufficient_quota":
                raise
            time.sleep(2 ** attempt)
    raise RuntimeError("still rate limited")
