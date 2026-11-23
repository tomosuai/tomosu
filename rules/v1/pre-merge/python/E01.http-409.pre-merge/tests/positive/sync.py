import time

import requests


def save(url, doc):
    for attempt in range(5):  # expect-finding
        resp = requests.put(url, json=doc, timeout=5)
        if resp.status_code == 409:
            time.sleep(1)
            continue
        return resp
