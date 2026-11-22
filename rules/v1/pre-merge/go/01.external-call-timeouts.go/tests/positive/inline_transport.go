package shop

import "net/http"

// A proxy-aware client whose transport sets no limit of its own.
func webhookClient(proxy func(*http.Request) (*http.Request, error)) *http.Client {
	return &http.Client{ // expect-finding
		Transport: &http.Transport{MaxIdleConnsPerHost: 4},
	}
}
