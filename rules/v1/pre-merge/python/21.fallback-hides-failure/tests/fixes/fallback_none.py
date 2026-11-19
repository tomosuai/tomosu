import logging

import requests

log = logging.getLogger(__name__)


def exchange_rate(currency):
    try:
        return requests.get("https://fx.example.invalid/" + currency, timeout=5).json()["rate"]
    except Exception:
        return None
