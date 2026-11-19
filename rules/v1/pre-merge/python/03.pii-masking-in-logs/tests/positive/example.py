import logging

log = logging.getLogger(__name__)


def login(email, password):
    log.info("login attempt for %s", email)  # expect-finding
    log.debug(f"checking credentials {email} / {password}")  # expect-finding
    return check(email, password)


def check(email, password):
    return bool(email and password)
