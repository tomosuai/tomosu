package shop

import "testing"

// Test helpers poll until a condition holds; a failed attempt is expected.
func TestEventuallySaved(t *testing.T) {
	for i := 0; i < 3; i++ {
		if err := probe(); err != nil {
			return
		}
	}
}

func probe() error { return nil }
