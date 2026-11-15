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
