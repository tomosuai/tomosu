package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/models"
)

// ListModels asks the model provider the Settings form describes (saved
// settings with the form's llm.* values on top, nothing saved) for the
// models it offers. Only the key goes to the provider: Settings' Load models.
func (c *console) ListModels(changes map[string]string) ([]string, error) {
	cur := c.current()
	if cur == nil {
		return nil, errors.New("needs the running engine")
	}
	next := *cur
	for k, v := range changes {
		if !strings.HasPrefix(k, "llm.") {
			continue
		}
		v = strings.TrimSpace(v)
		if v == "" && config.IsSecret(k) {
			continue
		}
		if err := next.Set(k, v); err != nil {
			return nil, err
		}
	}
	mc := next.ModelsConfig()
	if name := models.KeyEnv(mc.Provider); mc.APIKey == "" && name != "" {
		mc.APIKey = strings.TrimSpace(os.Getenv(name))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return models.ListModels(ctx, mc, nil)
}
