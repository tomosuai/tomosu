from concurrent.futures import ThreadPoolExecutor

pool = ThreadPoolExecutor(max_workers=4)


def schedule(orders):
    for order in orders:
        pool.submit(send_receipt, order)  # expect-finding
