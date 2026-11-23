import time

import httpx
import requests

HTTP_TIMEOUT = 1800  # seconds: long generations can take this long


def generate(prompt):
    return requests.post("https://llm.example.invalid/v1/generate", json={"prompt": prompt}, timeout=HTTP_TIMEOUT)


def summarize(text):
    return httpx.post("https://llm.example.invalid/v1/summarize", json={"text": text}, timeout=1200)


def nightly_loop(run):
    while True:
        run()
        time.sleep(86400)


def hourly_loop(run):
    while True:
        run()
        time.sleep(3600)
