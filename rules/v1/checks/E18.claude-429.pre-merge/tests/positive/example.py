import anthropic

client = anthropic.Anthropic()


def answer(q):
    while True:  # expect-finding
        try:
            return client.messages.create(model="m", max_tokens=512, messages=[{"role": "user", "content": q}])
        except Exception:
            pass
