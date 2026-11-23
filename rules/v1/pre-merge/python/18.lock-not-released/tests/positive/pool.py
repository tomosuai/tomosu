import threading

slots = threading.BoundedSemaphore(4)


def render(job):
    slots.acquire()  # expect-finding
    out = job.run()
    slots.release()
    return out
