import time
import uuid

import requests


def charge(url, payload):
    for attempt in range(3):  # expect-finding
        headers = {"Idempotency-Key": str(uuid.uuid4())}
        try:
            return requests.post(url, json=payload, headers=headers, timeout=10)
        except requests.Timeout:
            time.sleep(2 ** attempt)
