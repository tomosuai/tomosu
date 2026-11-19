import logging
import requests

log = logging.getLogger(__name__)


def notify(url, event):
    try:
        requests.post(url, json=event, timeout=5)
    except Exception:
        log.exception("notify failed")


def shutdown(conn):
    try:
        conn.close()
    except Exception:
        pass


def parse(raw):
    try:
        return int(raw)
    except ValueError:
        pass


def report(path):
    try:
        with open(path) as f:
            return f.read()
    except Exception as e:
        print(f"could not read {path}: {e}")
        raise


def to_int(raw):
    try:
        return int(raw)
    except Exception:
        return 0


def record(collector, n):
    try:
        collector.record_connection_count(counter=n)
    except Exception:
        pass


def resubscribe(self, pubsub, node):
    try:
        pubsub.subscribe(**self.channels)
    except Exception:
        # Drop the broken connection so the next refresh re-creates it.
        self._cleanup_node(node.name)
