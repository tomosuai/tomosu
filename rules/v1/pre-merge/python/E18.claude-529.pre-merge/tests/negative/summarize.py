import logging

from anthropic import Anthropic

client = Anthropic(timeout=30)
fast = Anthropic(timeout=10, max_retries=0)
logger = logging.getLogger(__name__)


def summarize(text):
    return client.messages.create(model="claude-haiku-4-5", max_tokens=300, messages=[{"role": "user", "content": text}])


def preview(text):
    try:
        return fast.messages.create(model="claude-haiku-4-5", max_tokens=300, messages=[{"role": "user", "content": text}])
    except Exception:
        logger.warning("preview unavailable")
        return None
