import datetime
from datetime import datetime as dt


def stamp_order(order):
    order["created_at"] = datetime.datetime.now()  # expect-finding
    return order


def legacy_stamp(order):
    order["created_at"] = datetime.datetime.utcnow()  # expect-finding
    return order


def aliased(order):
    order["created_at"] = dt.now()  # expect-finding
    return order
