"""Sends steady traffic to the demo shop so every planted problem shows up."""

import os
import random
import sys
import threading
import time

import requests

SHOP = os.environ.get("SHOP_URL", "http://localhost:8000")
WORKERS = int(os.environ.get("WORKERS", "4"))
PAUSE = float(os.environ.get("PAUSE_SECONDS", "0.2"))

calls = [
    (5, lambda s: s.post(SHOP + "/checkout", json={"items": ["sku-1", "sku-2"], "card": "tok_demo"}, timeout=30)),
    (5, lambda s: s.get(SHOP + "/quote/sku-%d" % random.randint(1, 5), timeout=30)),
    (4, lambda s: s.get(SHOP + "/orders", timeout=30)),
    (6, lambda s: s.get(SHOP + "/products/top", timeout=30)),
    (3, lambda s: s.post(SHOP + "/notify", json={"event": "order_paid"}, timeout=30)),
    (2, lambda s: s.post(SHOP + "/summarize", json={"text": "Customer asked about delivery times."}, timeout=60)),
    (3, lambda s: s.post(SHOP + "/signup", json={"email": "user-%d@example.com" % random.randint(1, 20)}, timeout=30)),
    (3, lambda s: s.get(SHOP + "/price/sku-%d" % random.randint(1, 5), params={"customer": "c-%d" % random.randint(1, 10**6)}, timeout=30)),
    (2, lambda s: s.post(SHOP + "/orders/queue", json={"tag": "ok-%d" % random.randint(1, 10**6)}, timeout=30)),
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


def wait_for_shop():
    for _ in range(120):
        try:
            if requests.get(SHOP + "/health", timeout=2).ok:
                return
        except requests.RequestException:
            pass
        time.sleep(1)
    sys.exit("shop did not start")


if __name__ == "__main__":
    wait_for_shop()
    for _ in range(WORKERS):
        threading.Thread(target=worker, daemon=True).start()
    while True:
        time.sleep(30)
        with lock:
            print("requests sent: %d ok, %d failed" % (sent["ok"], sent["error"]), flush=True)
