import time

import requests


def poll(url):
    while True:
        try:
            resp = requests.get(url, timeout=10)
            handle(resp)
            time.sleep(5)
        except requests.RequestException:
            time.sleep(5)
            continue


def handle(resp):
    pass
