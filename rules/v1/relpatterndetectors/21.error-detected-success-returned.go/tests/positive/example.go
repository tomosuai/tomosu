package shop

import (
	"encoding/json"
	"net/http"
	"os"
)

func saveReceipt(path string, body []byte) error {
	if err := os.WriteFile(path, body, 0o600); err != nil { // expect-finding
		return nil
	}
	return nil
}

func publish(c *http.Client, req *http.Request) {
	_, err := c.Do(req)
	if err != nil { // expect-finding
	}
}

func decode(raw []byte) map[string]string {
	out := map[string]string{}
	if err := json.Unmarshal(raw, &out); err != nil { // expect-finding
		out = map[string]string{}
	}
	return out
}
