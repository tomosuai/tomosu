import threading

slots = threading.BoundedSemaphore(4)


def render(job):
    slots.acquire()
    try:
        return job.run()
    finally:
        slots.release()


def render_with(job):
    with slots:
        return job.run()
