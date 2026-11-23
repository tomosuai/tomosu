import threading

import requests

_lock = threading.Lock()
_rates = {}


def rate(currency):
    with _lock:
        cached = _rates.get(currency)
    if cached is not None:
        return cached
    fresh = requests.get(f"https://rates.example.invalid/{currency}", timeout=5).json()
    with _lock:
        _rates[currency] = fresh
    return fresh
