from prometheus_client import Counter

REQUESTS = Counter("http_requests_total", "Requests", ["route", "method", "status"])


def record(request, response):
    route = request.scope["route"].path
    REQUESTS.labels(route=route, method=request.method, status=response.status_code).inc()
