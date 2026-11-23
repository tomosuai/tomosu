# allow-finding: 14.webhook-signature-verification (the webhook also accepts unsigned requests)
# allow-finding: 11.rate-limiting-middleware (this example is clean for its own rule; the code also has this other problem)
import asyncio

from fastapi import FastAPI, Request

app = FastAPI()
active_tasks = {}


def start_observer(call_id):
    # Only ever called from async handlers: one event loop thread, no race.
    active_tasks.pop(call_id, None)
    active_tasks[call_id] = asyncio.get_running_loop().create_future()


@app.post("/webhook")
async def webhook(request: Request):
    body = await request.json()
    start_observer(body["call_id"])
    return {"ok": True}
