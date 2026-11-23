import threading

_lock = threading.Lock()
_sessions = {}


async def refresh(store, user):
    with _lock:
        _sessions[user] = await store.load(user)  # expect-finding
