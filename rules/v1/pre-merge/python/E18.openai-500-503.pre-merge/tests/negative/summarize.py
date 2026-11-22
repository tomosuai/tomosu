import logging

from openai import OpenAI

client = OpenAI(timeout=30)
fast = OpenAI(timeout=10, max_retries=0)
logger = logging.getLogger(__name__)


def summarize(text):
    return client.chat.completions.create(model="gpt-4o-mini", max_tokens=300, messages=[{"role": "user", "content": text}])


def preview(text):
    try:
        return fast.chat.completions.create(model="gpt-4o-mini", max_tokens=300, messages=[{"role": "user", "content": text}])
    except Exception:
        logger.warning("preview unavailable")
        return None
