import logging
import requests

log = logging.getLogger(__name__)


def notify(url, event):
    try:
        requests.post(url, json=event, timeout=5)
    except Exception:
        log.exception("notify failed")


def shutdown(conn):
    try:
        conn.close()
    except Exception:
        pass


def parse(raw):
    try:
        return int(raw)
    except ValueError:
        pass
