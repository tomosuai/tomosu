import logging

from openai import OpenAI

client = OpenAI(timeout=30)
log = logging.getLogger(__name__)


def classify(text):
    label = "unknown"
    try:
        reply = client.chat.completions.create(model="gpt-4o", messages=[{"role": "user", "content": text}], max_tokens=5)
        label = reply.choices[0].message.content
    except Exception:
        log.exception("classification failed")
    return label
