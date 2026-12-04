# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

import requests
from fastapi import FastAPI

app = FastAPI()


def charge(amount):
    return requests.post("https://pay.example/charge", json={"amount": amount}).json()


@app.post("/checkout")
def checkout(amount: int):
    return charge(amount)
