"""Demo support bot: summarises and classifies support tickets with a model
reached through a LiteLLM Proxy, the way many teams call their models.

The summarise path is deliberately unreliable; the classify path is the
same call done right, so the engine has one thing to flag and one to leave
alone. Do not copy the planted pattern.
"""

import logging
import os

import openai
from fastapi import FastAPI, HTTPException

# The LiteLLM Proxy speaks the OpenAI API, so the app uses the OpenAI SDK.
LITELLM_URL = os.environ.get("LITELLM_URL", "http://localhost:4000")
LITELLM_KEY = os.environ.get("LITELLM_KEY", "sk-demo-litellm-key")
MODEL = os.environ.get("MODEL", "support-model")

app = FastAPI(title="demo-support-bot")
log = logging.getLogger("support")
log.setLevel(logging.INFO)
logging.basicConfig(level=logging.INFO)

# SDK retries switched off: the loop below does its own.
llm = openai.OpenAI(base_url=LITELLM_URL + "/v1", api_key=LITELLM_KEY, max_retries=0, timeout=30.0)

# One layer owns retries: the LiteLLM Proxy already retries each call and
# waits for Retry-After (router_settings in demo/litellm/config.yaml), so the
# app does not retry again on top of it.
proxy_owned_llm = openai.OpenAI(base_url=LITELLM_URL + "/v1", api_key=LITELLM_KEY, max_retries=0, timeout=30.0)


def ask(client, instruction, text):
    return client.chat.completions.create(
        model=MODEL,
        messages=[{"role": "system", "content": instruction}, {"role": "user", "content": text}],
    )


# Planted: when the model is rate limited, this retries at once, ignoring
# the Retry-After delay the provider sent. The LiteLLM Proxy already retried
# each attempt, so one ticket can become many calls to a provider that is
# asking everyone to slow down.
def summarize_ticket(text):
    for attempt in range(4):
        try:
            r = llm.chat.completions.create(
                model=MODEL,
                messages=[{"role": "system", "content": "Summarise this support ticket in one line."},
                          {"role": "user", "content": text}],
            )
            return r.choices[0].message.content
        except openai.RateLimitError:
            log.warning("model rate limited, retrying (attempt %d)", attempt + 1)
            continue
    raise HTTPException(status_code=503, detail="model busy, try again later")


# Done right: one attempt from the app, the proxy's retries behind it, and a
# clear error to the caller when the provider is still busy.
def classify_ticket(text):
    try:
        r = ask(proxy_owned_llm, "Answer with one word: billing, delivery or other.", text)
    except openai.RateLimitError:
        log.warning("model still rate limited after the proxy's retries")
        raise HTTPException(status_code=503, detail="model busy, try again later")
    return r.choices[0].message.content


@app.post("/tickets/summarize")
def summarize(ticket: dict):
    return {"summary": summarize_ticket(ticket.get("text", ""))}


@app.post("/tickets/classify")
def classify(ticket: dict):
    return {"category": classify_ticket(ticket.get("text", ""))}


@app.get("/health")
def health():
    return {"ok": True}
