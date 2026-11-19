package shop

import "net/http"

func feed(url string) error {
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	return ingest(resp.Body)
}
