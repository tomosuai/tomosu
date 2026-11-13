from datetime import datetime


def record_event(name):
    # The name "datetime" is bound to the class, so "import datetime" cannot be added.
    return {"name": name, "at": datetime.now()}
