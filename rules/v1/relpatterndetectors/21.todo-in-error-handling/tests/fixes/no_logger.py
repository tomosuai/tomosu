import json


class Config:
    def load(self, path):
        try:
            with open(path) as fh:
                return json.load(fh)
        except OSError:  # FIXME: handle a missing file
            pass
