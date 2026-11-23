package shop

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
)

var requests = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "http_requests_total"}, []string{"route", "method"})

func record(route string, r *http.Request) {
	requests.WithLabelValues(route, r.Method).Inc()
}
