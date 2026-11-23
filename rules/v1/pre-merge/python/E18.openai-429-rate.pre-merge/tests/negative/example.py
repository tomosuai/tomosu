# allow-finding: 01.model-call-timeouts (this example is clean for its own rule; the code also has this other problem)
# allow-finding: E18.openai-429-billing.pre-merge (it also retries quota errors like rate limits)
import random
import time
import openai
from openai import OpenAI

client = OpenAI()


def summarize(text):
    for attempt in range(5):
        try:
            r = client.chat.completions.create(model="m", messages=[{"role": "user", "content": text}])
            return r.choices[0].message.content
        except openai.RateLimitError as e:
            retry_after = float(e.response.headers.get("retry-after", 2 ** attempt))
            time.sleep(retry_after + random.random())
