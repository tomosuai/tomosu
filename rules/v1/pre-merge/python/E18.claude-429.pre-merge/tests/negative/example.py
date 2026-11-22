# allow-finding: 01.model-call-timeouts (this example is clean for its own rule; the code also has this other problem)
import anthropic

client = anthropic.Anthropic(max_retries=4)


def answer(q):
    # The SDK retries with backoff and honours retry-after itself.
    return client.messages.create(model="m", max_tokens=512, messages=[{"role": "user", "content": q}])
