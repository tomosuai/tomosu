# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

from fastapi import FastAPI
from redis.cluster import RedisCluster
from redis.exceptions import TryAgainError

app = FastAPI()
cache = RedisCluster(host="cache", port=6379)


def add_to_cart(cart_id, sku):
    while True:
        try:
            cache.hincrby("cart:" + cart_id, sku, 1)
            return
        except TryAgainError:
            continue


@app.post("/cart")
def cart(cart_id: str, sku: str):
    add_to_cart(cart_id, sku)
    return {"ok": True}
