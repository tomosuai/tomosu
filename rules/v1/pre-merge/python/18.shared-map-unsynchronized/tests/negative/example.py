# allow-finding: 11.rate-limiting-middleware (this example is clean for its own rule; the code also has this other problem)
import threading

from flask import Flask

app = Flask(__name__)
SESSIONS = {}
_lock = threading.Lock()


@app.route("/login", methods=["POST"])
def login():
    with _lock:
        SESSIONS["u"] = "token"
    local = {}
    local["x"] = 1
    return "ok"


def warm_up():
    SESSIONS["boot"] = "1"
