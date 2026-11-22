package shop

import (
	"net/http"
	"strconv"
)

// A missing cookie is not a failure; "" is the documented "not set".
func cookieValue(r *http.Request, name string) string {
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

type account struct{ ID int }

// nil is the "not found" every caller checks.
func accountFor(load func(int) (*account, error), id int) *account {
	a, err := load(id)
	if err != nil {
		return nil
	}
	return a
}

// The comment records why the failure is not passed on.
func optionalLimit(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		// An unset or malformed limit means "no limit"; the form already
		// rejected anything a person typed.
		return 0, nil
	}
	return n, nil
}
