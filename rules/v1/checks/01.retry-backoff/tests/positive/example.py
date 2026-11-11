import requests


def charge(url, body):
    for attempt in range(5):  # expect-finding
        try:
            return requests.post(url, json=body, timeout=5)
        except requests.ConnectionError:
            continue


def poll(url):
    while True:  # expect-finding
        try:
            r = requests.get(url, timeout=5)
            break
        except Exception:
            pass
    return r
