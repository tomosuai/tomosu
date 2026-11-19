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
        log.error("refund failed: %s", e)  # expect-finding
        raise HTTPException(status_code=502)
    return {"ok": True}
