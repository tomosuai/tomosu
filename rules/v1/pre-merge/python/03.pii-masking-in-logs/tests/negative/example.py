import hashlib
import logging

log = logging.getLogger(__name__)


def mask_email(email):
    name, _, domain = email.partition("@")
    return name[:1] + "***@" + domain


def login(email, password, user_id):
    log.info("login attempt for %s", mask_email(email))
    log.warning("invalid password for user %s", user_id)
    log.debug(f"login key {hashlib.sha256(email.encode()).hexdigest()}")
    return bool(email and password)
