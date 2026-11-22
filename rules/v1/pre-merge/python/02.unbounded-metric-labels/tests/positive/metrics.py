from prometheus_client import Counter, Histogram

REQUESTS = Counter("http_requests_total", "Requests", ["path", "method"])
LATENCY = Histogram("order_seconds", "Order handling", ["customer"])


def record(request, customer_id, seconds):
    REQUESTS.labels(path=request.url.path, method=request.method).inc()  # expect-finding
    LATENCY.labels(customer_id).observe(seconds)  # expect-finding
