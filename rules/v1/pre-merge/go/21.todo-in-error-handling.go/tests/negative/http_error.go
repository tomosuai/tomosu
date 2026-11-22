package shop

import "net/http"

func pin(w http.ResponseWriter, r *http.Request, save func() error) {
	if err := save(); err != nil {
		// TODO: tell the user which post failed
		http.Error(w, "could not pin post", http.StatusInternalServerError)
		return
	}
}
