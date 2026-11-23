# allow-finding: 18.lock-not-released (add_listener releases the lock without try/finally)
def load_user(pool, user_id):
    conn = pool.getconn()
    try:
        cur = conn.cursor()
        cur.execute("SELECT name FROM users WHERE id = %s", (user_id,))
        return cur.fetchone()
    finally:
        conn.close()


def ping(pool):
    with pool.connect() as conn:
        return conn.execute("SELECT 1")


import sqlite3
import threading


class Store:
    def __init__(self, path):
        # Owned by the object; close() releases it.
        self._conn = sqlite3.connect(path, check_same_thread=False)
        self._conn.execute("CREATE TABLE IF NOT EXISTS kv (k TEXT PRIMARY KEY, v TEXT)")
        if not self._conn.execute("SELECT 1").fetchone():
            self._conn.close()
            raise RuntimeError("store unusable")

    def close(self):
        self._conn.close()


_guard = threading.Lock()


def add_listener(listeners, fn):
    lock = _guard
    lock.acquire()
    listeners.append(fn)
    lock.release()


def open_db(path):
    # Makes the connection and hands it to the caller; commit() only ends the
    # set-up transaction, it does not give the connection back.
    conn = sqlite3.connect(path)
    conn.execute("CREATE TABLE IF NOT EXISTS t (id INTEGER)")
    conn.commit()
    return conn
