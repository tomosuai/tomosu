from anthropic import Anthropic

client = Anthropic(timeout=30, max_retries=0)


def summarize(text):
    return client.messages.create(model="claude-haiku-4-5", max_tokens=300, messages=[{"role": "user", "content": text}])  # expect-finding
