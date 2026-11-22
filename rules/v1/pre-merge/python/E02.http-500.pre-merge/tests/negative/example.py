# allow-finding: 11.rate-limiting-middleware (this example is clean for its own rule; the code also has this other problem)
import requests
from fastapi import FastAPI, HTTPException

app = FastAPI()


@app.post("/orders/{order_id}/ship")
def ship(order_id: str):
    try:
        resp = requests.post(f"https://shipping.internal/shipments/{order_id}", timeout=5)
        resp.raise_for_status()
    except requests.HTTPError:
        raise HTTPException(status_code=502, detail="shipping is unavailable, try again later")
    return {"tracking": resp.json()["tracking"]}


def shipping_status(order_id):
    resp = requests.get(f"https://shipping.internal/shipments/{order_id}", timeout=5)
    resp.raise_for_status()
    return resp.json()
