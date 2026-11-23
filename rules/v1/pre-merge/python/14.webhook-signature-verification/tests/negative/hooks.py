# allow-finding: 11.rate-limiting-middleware (the app has no rate limiting; this example is about the signature)
import os

import stripe
from fastapi import FastAPI, HTTPException, Request

app = FastAPI()


@app.post("/webhooks/payments")
async def payment_hook(request: Request):
    payload = await request.body()
    try:
        event = stripe.Webhook.construct_event(payload, request.headers.get("stripe-signature"), os.environ["STRIPE_WEBHOOK_SECRET"])
    except stripe.SignatureVerificationError:
        raise HTTPException(status_code=400)
    if event["type"] == "payment_intent.succeeded":
        mark_paid(event["data"]["object"]["metadata"]["order_id"])
    return {"ok": True}
