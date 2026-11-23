import queue

events = queue.Queue(maxsize=1000)
unbounded = queue.Queue()


def accept(event):
    try:
        events.put(event, timeout=0.5)
    except queue.Full:
        return False
    unbounded.put(event)
    return True
