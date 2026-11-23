import time

from psycopg import errors


def claim(conn):
    try:
        return conn.execute("SELECT id FROM jobs WHERE state = 'new' FOR UPDATE NOWAIT").fetchall()
    except errors.LockNotAvailable:
        return []


def next_job(conn):
    return conn.execute("SELECT id FROM jobs WHERE state = 'new' FOR UPDATE SKIP LOCKED LIMIT 1").fetchone()
