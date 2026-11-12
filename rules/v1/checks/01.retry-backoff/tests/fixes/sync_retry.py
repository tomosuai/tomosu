import logging

import requests

log = logging.getLogger(__name__)


def fetch_profile(user_id):
    for attempt in range(5):
        try:
            return requests.get(f"https://profiles.example.invalid/{user_id}", timeout=5).json()
        except requests.RequestException as exc:
            log.warning("profile fetch failed: %s", exc)
    return None
