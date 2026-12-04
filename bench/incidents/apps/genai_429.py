# Copyright 2026 Tomosu AI Inc and the Tomosu contributors
# SPDX-License-Identifier: AGPL-3.0-only
# Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

import openai
from fastapi import FastAPI
from openai import OpenAI

app = FastAPI()
client = OpenAI(timeout=30)


def summarize(text):
    for attempt in range(5):
        try:
            r = client.chat.completions.create(model="m", messages=[{"role": "user", "content": text}])
            return r.choices[0].message.content
        except openai.RateLimitError:
            continue


@app.post("/summary")
def summary(text: str):
    return {"summary": summarize(text)}
