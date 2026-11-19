import time

import requests


def submit(payload):
    for attempt in range(5):  # expect-finding
        try:
            requests.put("https://forms.internal/submit", json=payload, timeout=5).raise_for_status()
            return
        except Exception:
            time.sleep(2 ** attempt)
