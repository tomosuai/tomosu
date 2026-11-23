import time

import requests


def poll(url):
    while True:  # expect-finding
        try:
            resp = requests.get(url, timeout=10)
            handle(resp)
            time.sleep(5)
        except requests.RequestException:
            continue


def handle(resp):
    pass
