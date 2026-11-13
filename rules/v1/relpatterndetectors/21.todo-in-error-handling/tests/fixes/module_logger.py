import logging

logger = logging.getLogger("sync")


def sync(client):
    try:
        client.push()
    except ConnectionError:
        # TODO: retry later
        return False
