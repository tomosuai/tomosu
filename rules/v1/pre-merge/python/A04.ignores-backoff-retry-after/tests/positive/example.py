import litellm


def summarize(text):
    while True:  # expect-finding
        try:
            return litellm.completion(model="gpt-4o", messages=[{"role": "user", "content": text}])
        except Exception:
            continue


def classify(text):
    for attempt in range(5):  # expect-finding
        try:
            return litellm.completion(model="gpt-4o", messages=[{"role": "user", "content": text}])
        except litellm.exceptions.APIConnectionError:
            pass
    return None
