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


def search_tool(query):
    # An agent tool: the error text is the answer, and the model can see it failed.
    try:
        resp = requests.post("https://search.example.invalid/q", json={"q": query}, timeout=10)
        resp.raise_for_status()
        return resp.text
    except Exception as exc:
        return f"Search failed: {exc}"


def sync_owner(db, item):
    try:
        owner = requests.get(item["owner_url"], timeout=5).json()
    except Exception as exc:
        # The failure is kept on the row for someone to look at.
        db.execute("UPDATE items SET sync_error = %s WHERE id = %s", (str(exc)[:200], item["id"]))
        return None
    return owner


def is_web_link(text):
    import urllib.parse

    try:
        return urllib.parse.urlparse(text).scheme.lower() in ("http", "https")
    except Exception:
        return False
