package shop

import "fmt"

func load(id string, err error) error {
	return fmt.Errorf("load order %s: %w", id, err)
}

func label(id string, n int) error {
	return fmt.Errorf("order %s has %v items", id, n)
}
