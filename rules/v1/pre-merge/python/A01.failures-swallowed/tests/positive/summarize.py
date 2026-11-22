import anthropic
import litellm

client = anthropic.Anthropic(timeout=30)


def summarize(text):
    summary = ""
    try:
        reply = client.messages.create(model="claude-x", max_tokens=200, messages=[{"role": "user", "content": text}])
        summary = reply.content[0].text
    except (anthropic.APIError, ValueError):  # expect-finding
        pass
    return summary


def tag(text):
    try:
        return litellm.completion(model="gpt-4o", messages=[{"role": "user", "content": text}])
    except Exception:  # expect-finding
        pass
