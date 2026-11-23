package shop

import (
	"encoding/json"
	"os"
)

type Receipt struct {
	ID    string
	Total int
}

type store interface {
	Load(id string) (*Receipt, error)
	Put(id string, body []byte) error
}

// The write failed, yet the caller is told it succeeded.
func saveReceipt(path string, body []byte) error {
	if err := os.WriteFile(path, body, 0o600); err != nil { // expect-finding
		return nil
	}
	return nil
}

// The lookup failed; the caller gets a nil error with an empty receipt.
func findReceipt(s store, id string) (*Receipt, error) {
	r, err := s.Load(id)
	if err != nil { // expect-finding
		return &Receipt{}, nil
	}
	return r, nil
}

// No error result: an empty receipt stands in for the one that never loaded.
func receiptFor(s store, id string) *Receipt {
	r, err := s.Load(id)
	if err != nil { // expect-finding
		return &Receipt{}
	}
	return r
}

// No error result: a failed load reads as a receipt that totals nothing.
func receiptTotal(s store, id string) int {
	r, err := s.Load(id)
	if err != nil { // expect-finding
		return 0
	}
	return r.Total
}

// A TODO is not a reason.
func encodeReceipt(r *Receipt) []byte {
	b, err := json.Marshal(r)
	if err != nil { // expect-finding
		// TODO: surface this
		return []byte{}
	}
	return b
}

// The block falls through and the function goes on to report success.
func archive(s store, id string, body []byte) error {
	if err := s.Put("archive/"+id, body); err != nil { // expect-finding
	}
	return nil
}

// A func literal is judged by its own signature.
func batchSave(s store, items map[string][]byte) func() error {
	return func() error {
		for id, body := range items {
			if err := s.Put(id, body); err != nil { // expect-finding
				return nil
			}
		}
		return nil
	}
}
