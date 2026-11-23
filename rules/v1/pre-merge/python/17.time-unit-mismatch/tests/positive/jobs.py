import time

import requests


def wait_for_job(job_id):
    time.sleep(5000)  # expect-finding
    return requests.get(f"https://jobs.example.invalid/{job_id}", timeout=30000)  # expect-finding
