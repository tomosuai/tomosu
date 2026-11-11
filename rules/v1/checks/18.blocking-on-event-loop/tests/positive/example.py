import time
import requests
import subprocess


async def handler(url):
    time.sleep(1)  # expect-finding
    r = requests.get(url, timeout=5)  # expect-finding
    subprocess.run(["ls"])  # expect-finding
    return r.json()
