# allow-finding: 11.rate-limiting-middleware (this example is clean for its own rule; the code also has this other problem)
import logging

import requests
from fastapi import FastAPI, HTTPException

app = FastAPI()
log = logging.getLogger(__name__)


@app.post("/refunds")
def refund(body: dict):
    try:
        requests.post("https://payments.internal/refund", json=body, timeout=5).raise_for_status()
    except requests.RequestException as e:
        log.error("refund failed for order %s: %s", body.get("order_id"), e)
        raise HTTPException(status_code=502)
    return {"ok": True}


@app.post("/credits")
def credit(body: dict):
    try:
        requests.post("https://payments.internal/credit", json=body, timeout=5).raise_for_status()
    except requests.RequestException:
        log.exception("credit failed", extra={"account": body.get("account")})
        raise HTTPException(status_code=502)
    return {"ok": True}


def charge_card(body):
    # A helper, not a request handler: the handler that calls it logs with ids.
    try:
        requests.post("https://payments.internal/charge", json=body, timeout=5).raise_for_status()
    except requests.RequestException as e:
        log.error("charge failed: %s", e)
        raise
