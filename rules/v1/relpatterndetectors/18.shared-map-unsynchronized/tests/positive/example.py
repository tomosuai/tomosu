from flask import Flask

app = Flask(__name__)
SESSIONS = {}
hits = 0


@app.route("/login", methods=["POST"])
def login():
    global hits
    hits += 1  # expect-finding
    SESSIONS["u"] = "token"  # expect-finding
    return "ok"
