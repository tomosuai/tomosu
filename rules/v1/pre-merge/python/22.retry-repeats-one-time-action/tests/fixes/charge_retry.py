import requests

PAYMENTS = "https://payments.example.invalid"


def charge(order):
    for attempt in range(3):
        try:
            resp = requests.post(PAYMENTS + "/charges", json=order, timeout=10)
            resp.raise_for_status()
            return resp.json()
        except requests.RequestException:
            continue
    raise RuntimeError("charge failed")
