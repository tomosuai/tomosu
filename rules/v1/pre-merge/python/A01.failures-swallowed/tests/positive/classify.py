from openai import OpenAI

client = OpenAI(timeout=30)


def classify(text):
    label = "unknown"
    try:
        reply = client.chat.completions.create(model="gpt-4o", messages=[{"role": "user", "content": text}], max_tokens=5)
        label = reply.choices[0].message.content
    except Exception:  # expect-finding
        pass
    return label
