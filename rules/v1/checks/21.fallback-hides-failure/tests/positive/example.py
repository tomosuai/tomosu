import requests


def price(sku):
    try:
        return requests.get(f"https://pricing/{sku}", timeout=2).json()["price"]
    except Exception:  # expect-finding
        return 0


def recommendations(user):
    try:
        return requests.get("https://recs", params={"u": user}, timeout=2).json()
    except Exception:  # expect-finding
        return []
