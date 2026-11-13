package shop

import "net/http"

// fetch hands the response to the caller, who reads and closes it.
func fetch(url string) (*http.Response, error) {
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	return resp, nil
}
