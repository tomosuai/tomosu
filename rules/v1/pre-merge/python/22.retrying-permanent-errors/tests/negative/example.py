# allow-finding: E01.http-429.pre-merge (this example is clean for its own rule; the code also has this other problem)
import time

import requests


def submit(payload):
    for attempt in range(5):
        try:
            resp = requests.put("https://forms.internal/submit", json=payload, timeout=5)
            if 400 <= resp.status_code < 500 and resp.status_code not in (408, 429):
                raise ValueError(f"rejected: {resp.status_code}")
            resp.raise_for_status()
            return
        except requests.RequestException:
            time.sleep(2 ** attempt)
