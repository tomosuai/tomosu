import requests


def submit(url, payload, auth):
    # Headers are already passed; merging a new one in is not a drop-in change.
    for attempt in range(3):
        try:
            return requests.post(url, json=payload, headers={"Authorization": auth}, timeout=10)
        except requests.ConnectionError:
            continue
    return None
