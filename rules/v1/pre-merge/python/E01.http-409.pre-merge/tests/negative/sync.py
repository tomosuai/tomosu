import requests


def save(url, change):
    for attempt in range(5):
        current = requests.get(url, timeout=5).json()
        doc = change(current)
        resp = requests.put(url, json=doc, headers={"If-Match": current["etag"]}, timeout=5)
        if resp.status_code == 412:
            continue
        return resp
