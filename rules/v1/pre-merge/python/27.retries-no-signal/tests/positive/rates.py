import requests
from tenacity import retry, stop_after_attempt, wait_exponential


@retry(stop=stop_after_attempt(5), wait=wait_exponential(max=30))
def fetch_rates(url):  # expect-finding
    return requests.get(url, timeout=5).json()
