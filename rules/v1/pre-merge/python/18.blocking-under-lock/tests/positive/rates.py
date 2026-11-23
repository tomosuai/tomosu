import threading

import requests

_lock = threading.Lock()
_rates = {}


def rate(currency):
    with _lock:
        if currency not in _rates:
            _rates[currency] = requests.get(f"https://rates.example.invalid/{currency}", timeout=5).json()  # expect-finding
        return _rates[currency]
