from fastapi import FastAPI, Request

app = FastAPI()


@app.post("/webhooks/payments")
async def payment_hook(request: Request):  # expect-finding
    event = await request.json()
    if event["type"] == "payment.succeeded":
        mark_paid(event["data"]["order_id"])
    return {"ok": True}
