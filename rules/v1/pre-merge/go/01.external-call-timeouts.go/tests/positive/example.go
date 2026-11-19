package shop

import (
	"net/http"
	"net/url"
)

func quote(sku string) (*http.Response, error) {
	return http.Get("https://pricing.internal/quote/" + sku) // expect-finding
}

func charge(amount string) (*http.Response, error) {
	return http.PostForm("https://payments.internal/charge", url.Values{"amount": {amount}}) // expect-finding
}

func unboundedClient() *http.Client {
	return &http.Client{Transport: http.DefaultTransport} // expect-finding
}
