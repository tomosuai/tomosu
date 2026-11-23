// allow-finding: 21.error-value-discarded.go (this example is clean for its own rule; the code also has this other problem)
package main

import (
	"net/http"
	"time"
)

func main() {
	mux := http.NewServeMux()
	srv := &http.Server{Addr: ":8080", Handler: mux, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute}
	srv.ListenAndServe()
}
