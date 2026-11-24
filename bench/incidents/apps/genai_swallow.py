import logging

from fastapi import FastAPI
from openai import OpenAI

app = FastAPI()
client = OpenAI(timeout=30, max_retries=3)
log = logging.getLogger(__name__)


def summarize(text):
    try:
        r = client.chat.completions.create(model="m", messages=[{"role": "user", "content": text}])
        return r.choices[0].message.content
    except Exception:
        return ""


@app.post("/summary")
def summary(text: str):
    return {"summary": summarize(text)}
