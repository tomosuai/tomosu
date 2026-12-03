# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

import redis
from fastapi import FastAPI

app = FastAPI()
r = redis.Redis(host="cache")


def publish(event_id, kind):
    r.xadd("events", {"id": event_id, "kind": kind})


@app.post("/events")
def events(event_id: str, kind: str):
    publish(event_id, kind)
    return {"ok": True}
