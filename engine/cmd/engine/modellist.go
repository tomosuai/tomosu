// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/codestore"
	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/internal/brand"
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

// runtimeAgentReadiness says whether Tomosu Agent can turn production
// problems into fixes on the running engine (drafts for rule findings
// production points at, causes for problems no rule explains), and if not,
// exactly what is missing.
func runtimeAgentReadiness(cfg *config.Config, code *codestore.Store, recs *book.Book) (ok bool, detail, fix string) {
	var off []string
	if !config.On(cfg.LLM.Runtime) {
		off = append(off, "llm.runtime")
	}
	if !config.On(cfg.LLM.Draft) {
		off = append(off, "llm.draft")
	}
	if !config.On(cfg.LLM.Review) {
		off = append(off, "llm.review")
	}
	if len(off) > 0 {
		return false, strings.Join(off, ", ") + " off: production problems get rule fixes and written guidance only",
			"Settings → " + finding.Agent() + ": turn on " + strings.Join(off, ", ") + ", save, and restart"
	}
	if code == nil || recs == nil {
		return true, "on", ""
	}
	var repos, missing []string
	seen := map[string]bool{}
	for _, e := range code.Latest() {
		if e.Repo == "" || seen[e.Repo] {
			continue
		}
		seen[e.Repo] = true
		repos = append(repos, e.Repo)
		if recs.Source(e.Repo) == "" {
			missing = append(missing, e.Repo)
		}
	}
	switch {
	case len(repos) == 0:
		return false, "no code indexes yet, so production problems cannot be traced to code", "build one in CI with `" + brand.BinaryName + " index` (docs/code-indexes.md)"
	case len(missing) > 0:
		sort.Strings(missing)
		return false, fmt.Sprintf("no source folder for %s: the agent cannot read that code, so its production problems get rule fixes and guidance only", strings.Join(missing, ", ")),
			"set run.sources (or start with --source <repo>=<folder>) to a checkout of the running commit"
	}
	return true, fmt.Sprintf("on for %d repositor%s", len(repos), map[bool]string{true: "y", false: "ies"}[len(repos) == 1]), ""
}
