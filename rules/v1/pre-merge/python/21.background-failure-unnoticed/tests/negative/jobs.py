import logging
from concurrent.futures import ThreadPoolExecutor

log = logging.getLogger(__name__)
pool = ThreadPoolExecutor(max_workers=4)


def _log_failure(future):
    if future.exception():
        log.error("receipt failed", exc_info=future.exception())


def schedule(orders):
    for order in orders:
        future = pool.submit(send_receipt, order)
        future.add_done_callback(_log_failure)
