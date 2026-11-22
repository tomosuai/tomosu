def sync(client):
    try:
        client.push()
    except ConnectionError:
        # TODO: add metrics
        raise


def load(path):
    try:
        return open(path).read()
    except FileNotFoundError:
        # missing file means empty config
        return ""


try:
    from functools import cache as memoize
except ImportError:
    # TODO: drop this fallback once Python 3.8 support ends.
    from functools import lru_cache as _lru

    memoize = _lru(maxsize=None)
