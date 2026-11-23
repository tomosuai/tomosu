import time
import uuid

import requests


def charge(url, payload):
    headers = {"Idempotency-Key": str(uuid.uuid4())}
    for attempt in range(3):
        try:
            return requests.post(url, json=payload, headers=headers, timeout=10)
        except requests.Timeout:
            time.sleep(2 ** attempt)
