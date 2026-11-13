import requests


def upload(url, blob):
    resp = requests.put(
        url,
        data=blob,
        headers={"Content-Type": "application/octet-stream"},
    )
    return resp.status_code
