from apscheduler.schedulers.blocking import BlockingScheduler

scheduler = BlockingScheduler()


def send_digest():
    pass


scheduler.add_job(send_digest, "cron", hour=8)
scheduler.start()
