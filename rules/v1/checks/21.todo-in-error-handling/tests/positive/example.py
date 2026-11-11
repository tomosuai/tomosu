def sync(client):
    try:
        client.push()
    except ConnectionError:  # expect-finding
        # TODO: retry later
        return False


def load(path):
    try:
        return open(path).read()
    except OSError as e:  # expect-finding  FIXME handle missing file
        pass
