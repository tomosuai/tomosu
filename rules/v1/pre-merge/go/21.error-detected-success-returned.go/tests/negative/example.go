// allow-finding: 23.response-body-not-closed.go (this example is clean for its own rule; the code also has this other problem)
package shop

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
)

func saveReceipt(path string, body []byte) error {
	if err := os.WriteFile(path, body, 0o600); err != nil {
		return fmt.Errorf("write receipt %s: %w", path, err)
	}
	return nil
}

func publish(c *http.Client, req *http.Request) {
	_, err := c.Do(req)
	if err != nil {
		slog.Error("publish failed", "err", err)
	}
}

func decode(raw []byte) (map[string]string, error) {
	out := map[string]string{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func retryAll(items []string, send func(string) error) {
	for _, it := range items {
		if err := send(it); err != nil {
			continue
		}
	}
}
