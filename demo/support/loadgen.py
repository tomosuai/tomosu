"""Sends steady ticket traffic to the demo support bot."""

import os
import random
import sys
import threading
import time

import requests

BOT = os.environ.get("SUPPORT_URL", "http://localhost:8010")
WORKERS = int(os.environ.get("WORKERS", "3"))
PAUSE = float(os.environ.get("PAUSE_SECONDS", "0.3"))

TICKETS = [
    "My parcel has not arrived and the tracking page has not changed for a week.",
    "I was charged twice for the same order, please refund one of them.",
    "How do I change the delivery address on an order I placed this morning?",
    "The discount code from your email is not accepted at checkout.",
]
calls = [
    (3, lambda s: s.post(BOT + "/tickets/summarize", json={"text": random.choice(TICKETS)}, timeout=120)),
    (1, lambda s: s.post(BOT + "/tickets/classify", json={"text": random.choice(TICKETS)}, timeout=120)),
]
weights = [w for w, _ in calls]
sent = {"ok": 0, "error": 0}
lock = threading.Lock()


def worker():
    s = requests.Session()
    while True:
        _, call = random.choices(calls, weights=weights)[0]
        try:
            ok = call(s).status_code < 500
        except requests.RequestException:
            ok = False
        with lock:
            sent["ok" if ok else "error"] += 1
        time.sleep(PAUSE)


def wait_for_bot():
    for _ in range(180):
        try:
            if requests.get(BOT + "/health", timeout=2).ok:
                return
        except requests.RequestException:
            pass
        time.sleep(1)
    sys.exit("support bot did not start")


if __name__ == "__main__":
    wait_for_bot()
    for _ in range(WORKERS):
        threading.Thread(target=worker, daemon=True).start()
    while True:
        time.sleep(30)
        with lock:
            print("tickets sent: %d ok, %d failed" % (sent["ok"], sent["error"]), flush=True)
