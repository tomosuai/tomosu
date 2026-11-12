"""Warm the cache on start-up."""
import requests


class Warmer:
    def warm(self, keys):
        for key in keys:
            try:
                requests.get("https://cache.example.invalid/" + key, timeout=1)
            except Exception:
                continue
