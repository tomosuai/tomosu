import queue

events = queue.Queue(maxsize=1000)


def accept(event):
    events.put(event)  # expect-finding
