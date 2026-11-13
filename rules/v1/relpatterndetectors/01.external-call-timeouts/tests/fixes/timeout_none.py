import httpx


def fetch(url):
    # timeout=None is set on purpose here; replacing it is not a drop-in change.
    return httpx.get(url, timeout=None)
