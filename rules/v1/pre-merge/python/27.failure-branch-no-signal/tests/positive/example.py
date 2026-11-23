import requests


def notify(url, event):
    try:
        requests.post(url, json=event, timeout=5)
    except Exception:  # expect-finding
        pass


def process(session, items):
    for item in items:
        try:
            requests.put("https://store.example.invalid/items", json=item, timeout=5)
        except:  # expect-finding
            continue


import sqlite3


def remember(db_path, key, value):
    try:
        conn = sqlite3.connect(db_path)
        conn.execute("INSERT INTO kv VALUES (?, ?)", (key, value))
    except Exception:  # expect-finding
        value = None
    return value
