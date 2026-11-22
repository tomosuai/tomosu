import time

import requests


def wait_for_job(job_id):
    time.sleep(5)
    return requests.get(f"https://jobs.example.invalid/{job_id}", timeout=30)
