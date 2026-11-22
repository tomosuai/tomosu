import datetime
from datetime import timezone


def stamp_order(order):
    order["created_at"] = datetime.datetime.now(tz=datetime.timezone.utc)
    return order


def positional(order):
    order["created_at"] = datetime.datetime.now(timezone.utc)
    return order


def not_a_clock(order, when):
    order["created_at"] = when.now
    return order


def other_now(clock):
    return clock.now()


def banner():
    return "Started at " + datetime.datetime.now().strftime("%H:%M")


def local_aware():
    return datetime.datetime.now().astimezone()


def epoch_seconds():
    return datetime.datetime.now().timestamp()
