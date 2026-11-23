import asyncio

_lock = asyncio.Lock()
_sessions = {}


async def refresh(store, user):
    async with _lock:
        _sessions[user] = await store.load(user)
