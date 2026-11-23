package main

import "net/http"

func main() {
	mux := http.NewServeMux()
	go http.ListenAndServe(":9090", nil) // expect-finding
	srv := &http.Server{Addr: ":8080", Handler: mux} // expect-finding
	srv.ListenAndServe()
}
