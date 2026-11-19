import litellm


def summarize(text):
    while True:  # expect-finding
        try:
            return litellm.completion(model="gpt-4o", messages=[{"role": "user", "content": text}])
        except Exception:
            continue
