"""Fetch exchange rates."""
import requests

RATES_URL = "https://rates.example.invalid"


def latest(base):
    return requests.get(RATES_URL + "/latest", params={"base": base}).json()
