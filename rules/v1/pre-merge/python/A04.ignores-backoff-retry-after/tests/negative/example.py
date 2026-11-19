import random
import time

import litellm


def summarize(text):
    for attempt in range(5):
        try:
            return litellm.completion(model="gpt-4o", messages=[{"role": "user", "content": text}])
        except Exception:
            time.sleep(min(30, 2 ** attempt) * random.random())
    raise RuntimeError("model unavailable")
