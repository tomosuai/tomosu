from apscheduler.schedulers.background import BackgroundScheduler
from flask import Flask

app = Flask(__name__)
scheduler = BackgroundScheduler()


def send_digest():
    pass


scheduler.add_job(send_digest, "cron", hour=8)  # expect-finding
scheduler.start()


@app.route("/health")
def health():
    return "ok"
