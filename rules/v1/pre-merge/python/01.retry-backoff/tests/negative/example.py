# allow-finding: 22.retry-repeats-one-time-action (this example is clean for its own rule; the code also has this other problem)
import random
import time
import requests


def charge(url, body):
    for attempt in range(5):
        try:
            return requests.post(url, json=body, timeout=5)
        except requests.ConnectionError:
            time.sleep(min(2 ** attempt, 30) * random.random())


def process(items, url):
    # A loop over work items, not a retry: each failure moves to the next item.
    for item in items:
        try:
            requests.post(url, json=item, timeout=5)
        except requests.RequestException:
            continue
