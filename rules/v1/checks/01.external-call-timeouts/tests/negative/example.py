import requests
import httpx
import urllib.request


def fetch(url):
    return requests.get(url, timeout=5)


def passthrough(url, **kwargs):
    return requests.get(url, **kwargs)


def default_httpx(url):
    # httpx applies a 5 second default timeout
    return httpx.get(url)


def legacy(url):
    return urllib.request.urlopen(url, None, 10).read()


def lookup(d, k):
    return d.get(k)
