import datetime

import requests


def record_event(name):
    payload = {"name": name, "at": datetime.datetime.now()}
    return requests.post("https://events.example.invalid/record", json=payload, timeout=3)
