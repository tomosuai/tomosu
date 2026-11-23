import requests


def fetch_glossary(url):
    try:
        resp = requests.get(url, timeout=10)
        resp.raise_for_status()
    except Exception as e:
        # A command-line script: printing is how it reports.
        print(f"Warning: failed to fetch glossary: {e}")
        return None
    return resp.json()


if __name__ == "__main__":
    fetch_glossary("https://api.example.invalid/glossary")
