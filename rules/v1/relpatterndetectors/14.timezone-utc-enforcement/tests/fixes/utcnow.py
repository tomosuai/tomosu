import datetime


def record_event(name):
    # utcnow() takes no timezone argument, so no keyword can be added.
    return {"name": name, "at": datetime.datetime.utcnow()}
