import requests
from requests import post
import httpx
import urllib.request


def fetch(url):
    return requests.get(url)  # expect-finding


def send(url, body):
    s = requests.Session()
    s.post(url, json=body)  # expect-finding
    post(url, data=body)  # expect-finding


def unbounded(url):
    return httpx.get(url, timeout=None)  # expect-finding


def legacy(url):
    return urllib.request.urlopen(url).read()  # expect-finding
