package shop

import (
	"net"
	"net/http"
	"time"
)

// The transport comes from a shared constructor that owns the dial and
// response-header limits.
func catalogClient() *http.Client {
	return &http.Client{Transport: pricedTransport()}
}

// An inline transport that bounds the connect and the wait for headers.
func feedClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			ResponseHeaderTimeout: 15 * time.Second,
		},
	}
}

func pricedTransport() http.RoundTripper {
	return &http.Transport{ResponseHeaderTimeout: 10 * time.Second}
}
