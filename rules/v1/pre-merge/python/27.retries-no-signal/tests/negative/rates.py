import logging

import requests
from tenacity import before_sleep_log, retry, stop_after_attempt, wait_exponential

logger = logging.getLogger(__name__)


@retry(stop=stop_after_attempt(5), wait=wait_exponential(max=30), before_sleep=before_sleep_log(logger, logging.WARNING))
def fetch_rates(url):
    return requests.get(url, timeout=5).json()
