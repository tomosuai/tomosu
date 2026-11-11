import requests


def notify(url, event):
    try:
        requests.post(url, json=event, timeout=5)
    except Exception:  # expect-finding
        pass


def process(items):
    for item in items:
        try:
            handle(item)
        except:  # expect-finding
            continue
