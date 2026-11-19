package shop

import "net/http"

func status(url string) int {
	resp, _ := http.Get(url)
	return resp.StatusCode
}
