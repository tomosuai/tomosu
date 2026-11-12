import logging

import requests

logger = logging.getLogger("audit")


def record(event):
    try:
        requests.post("https://audit.example.invalid/events", json=event, timeout=3)
    except Exception:
        pass
