package shop

import "os"

func save(path string, body []byte) {
	if err := os.WriteFile(path, body, 0o600); err != nil { // expect-finding
		// TODO: handle disk full
	}
}
