import requests


def ping(url):
    try:
        requests.head(url, timeout=1)
    except Exception: pass
