"""Partner services the shop depends on: payments, pricing, notifications
and an AI provider. Each misbehaves now and then the way real dependencies
do: slow responses, 5xx errors and 429 rate limits with Retry-After."""

import os
import random
import time

from fastapi import FastAPI, Response

app = FastAPI(title="demo-partners")

# How often the AI provider answers 429 (the LiteLLM demo raises it).
AI_RATE_LIMIT_SHARE = float(os.environ.get("AI_RATE_LIMIT_SHARE", "0.3"))


@app.post("/charge")
def charge(order: dict, response: Response):
    if random.random() < 0.15:
        time.sleep(1.5)
        response.status_code = 503
        return {"error": "payment processor unavailable"}
    time.sleep(random.uniform(0.04, 0.12))
    return {"charged": True}


@app.get("/price/{sku}")
def price(sku: str):
    time.sleep(3 if random.random() < 0.05 else random.uniform(0.01, 0.05))
    return {"sku": sku, "price": 9.99}


@app.post("/notify")
def notify(event: dict, response: Response):
    if random.random() < 0.2:
        response.status_code = 500
        return {"error": "notification backend down"}
    return {"ok": True}


@app.post("/v1/chat/completions")
def completions(body: dict, response: Response):
    if random.random() < AI_RATE_LIMIT_SHARE:
        response.status_code = 429
        response.headers["Retry-After"] = "2"
        return {"error": {"message": "Rate limit reached", "type": "rate_limit_error", "code": "rate_limit_exceeded"}}
    time.sleep(random.uniform(0.2, 0.6))
    return {
        "id": "chatcmpl-demo", "object": "chat.completion", "created": int(time.time()), "model": body.get("model", "demo-model"),
        "choices": [{"index": 0, "finish_reason": "stop", "message": {"role": "assistant", "content": "A short summary."}}],
        "usage": {"prompt_tokens": 42, "completion_tokens": 7, "total_tokens": 49},
    }


@app.get("/health")
def health():
    return {"ok": True}
