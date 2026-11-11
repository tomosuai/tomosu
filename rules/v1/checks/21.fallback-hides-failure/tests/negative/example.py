import logging
import requests

log = logging.getLogger(__name__)


def price(sku):
    try:
        return requests.get(f"https://pricing/{sku}", timeout=2).json()["price"]
    except Exception:
        log.warning("pricing unavailable", exc_info=True)
        return None


def to_int(raw):
    try:
        return int(raw)
    except Exception:
        return 0
