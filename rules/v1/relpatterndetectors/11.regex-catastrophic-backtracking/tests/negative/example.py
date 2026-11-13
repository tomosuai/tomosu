import re

EMAIL = re.compile(r"^[a-zA-Z0-9.]+@example\.com$")


def is_token(s):
    return re.fullmatch(r"\w{1,64}", s) is not None


def words(s):
    return re.findall(r"(\w+)\s", s)
