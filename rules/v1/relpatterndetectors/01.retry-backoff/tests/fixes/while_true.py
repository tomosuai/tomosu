import requests


def wait_until_up(url):
    # No loop counter to base the wait on, so there is no drop-in change.
    while True:
        try:
            requests.get(url, timeout=2)
            break
        except requests.ConnectionError:
            pass
