import re

EMAIL = re.compile(r"^([a-zA-Z0-9]+)*@example\.com$")  # expect-finding


def is_token(s):
    return re.match(r"^(\w+\s?)+$", s) is not None  # expect-finding
