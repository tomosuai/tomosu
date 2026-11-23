import queue
import threading


def crawl(urls, fetch):
    # A one-off script: the queue holds a known list.
    todo = queue.Queue()
    for u in urls:
        todo.put(u)
    threading.Thread(target=lambda: fetch(todo.get())).start()
