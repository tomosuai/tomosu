package shop

import (
	"fmt"
	"os"
)

func save(path string, body []byte) error {
	if err := os.WriteFile(path, body, 0o600); err != nil {
		// TODO: retry once the disk is cleaned up
		return fmt.Errorf("save %s: %w", path, err)
	}
	return nil
}
