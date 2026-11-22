# allow-finding: 27.failure-branch-no-signal (this example is clean for its own rule; the code also has this other problem)
# allow-finding: A01.failures-swallowed (this example is clean for its own rule; the code also has this other problem)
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


import litellm


class ParseError(Exception):
    pass


def first_answer(models, prompt):
    # A fallback chain: each pass asks a different model.
    for model in models:
        try:
            return litellm.completion(model=model, messages=[{"role": "user", "content": prompt}])
        except Exception:
            continue
    return None


def ask_until_valid(prompt, parse):
    tries = 0
    while tries < 3:
        tries += 1
        try:
            return parse(litellm.completion(model="gpt-4o", messages=[{"role": "user", "content": prompt}]))
        except ParseError:
            prompt += "\nAnswer in the requested format."
    return None


def reformat(chain, text):
    rounds = 0
    while rounds < 2:
        rounds += 1
        try:
            return litellm.completion(model="gpt-4o", messages=[{"role": "user", "content": text}])
        except (NotImplementedError, AttributeError):
            text = text.strip()
    return None
