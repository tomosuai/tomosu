package shop

import (
	"io"
	"net/http"
)

func pingAll(urls []string) int {
	ok := 0
	for _, u := range urls {
		resp, err := http.Get(u)
		if err != nil {
			continue
		}
		io.Copy(io.Discard, resp.Body)
		ok++
	}
	return ok
}
