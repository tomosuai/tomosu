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
