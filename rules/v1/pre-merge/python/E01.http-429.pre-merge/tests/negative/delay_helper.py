import time

import requests


def _is_retryable(resp):
    return resp.status_code in (429, 500, 502, 503)


def _retry_delay(resp, attempt):
    # The wait comes from the server when it says how long.
    hint = resp.headers.get("Retry-After")
    if hint is not None:
        return float(hint)
    return min(2 ** attempt, 30)


def search(url, params, attempts=3):
    resp = None
    for attempt in range(attempts):
        resp = requests.get(url, params=params, timeout=10)
        if resp.ok:
            return resp.json()
        if not _is_retryable(resp):
            break
        time.sleep(_retry_delay(resp, attempt))
    raise RuntimeError(f"search failed: {resp.status_code if resp is not None else 'no response'}")
