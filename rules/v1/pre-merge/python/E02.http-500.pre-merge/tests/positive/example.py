import requests
from fastapi import FastAPI

app = FastAPI()


@app.post("/orders/{order_id}/ship")
def ship(order_id: str):
    resp = requests.post(f"https://shipping.internal/shipments/{order_id}", timeout=5)
    resp.raise_for_status()  # expect-finding
    return {"tracking": resp.json()["tracking"]}
