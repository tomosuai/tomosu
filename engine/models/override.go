package models

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Pro prompts and the Pro program (cmd/tomosu-pro).
//
// For a Pro account the model calls can run inside the Pro program, which holds Pro system prompts encrypted under their
// own keys (they are never in this repository). Two small seams make that possible without changing anything for everyone else:
//
//   - SetPromptOverrides: named system prompts that replace (or, with {{default}}, extend) the open ones. Only the Pro program
//     sets them, in memory, after opening its encrypted prompts.
//   - SetRunner: the engine's hook that sends a call to the Pro program instead of making it here. Nothing is set for a free
//     user, so every call is made exactly as before.

var (
	ovMu      sync.RWMutex
	overrides map[string]string
)

// SetPromptOverrides installs the Pro prompts, by name: validate, draft, draftbatch, review.
func SetPromptOverrides(m map[string]string) {
	ovMu.Lock()
	overrides = m
	ovMu.Unlock()
}

// withOverride returns the named Pro prompt when one is installed: its text, with {{default}} replaced by the open prompt.
func withOverride(name, built string) string {
	ovMu.RLock()
	o, ok := overrides[name]
	ovMu.RUnlock()
	if !ok || strings.TrimSpace(o) == "" {
		return built
	}
	if strings.Contains(o, "{{default}}") {
		return strings.ReplaceAll(o, "{{default}}", built)
	}
	return o
}

// Runner performs a model call somewhere else (the Pro program). It returns handled=false to let the caller make the call here.
// call names the operation; in is its input; out receives its result (JSON round trip).
type Runner func(ctx context.Context, call string, cfg Config, in any, out any) (handled bool, err error)

var runner atomic.Pointer[Runner]

// SetRunner installs (or, with nil, removes) the hook.
func SetRunner(r Runner) {
	if r == nil {
		runner.Store(nil)
		return
	}
	runner.Store(&r)
}

func viaRunner(ctx context.Context, call string, cfg Config, in, out any) (bool, error) {
	if r := runner.Load(); r != nil {
		return (*r)(ctx, call, cfg, in, out)
	}
	return false, nil
}

// WireConfig is a Config without its key, for passing a call to the Pro program (the key travels in an environment variable).
type WireConfig struct {
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	BaseURL         string `json:"base_url,omitempty"`
	TimeoutMS       int64  `json:"timeout_ms,omitempty"`
	MaxOutputTokens int    `json:"max_output_tokens,omitempty"`
}

// ToWire drops the key.
func (c Config) ToWire() WireConfig {
	return WireConfig{Provider: c.Provider, Model: c.Model, BaseURL: c.BaseURL, TimeoutMS: c.Timeout.Milliseconds(), MaxOutputTokens: c.MaxOutputTokens}
}

// FromWire rebuilds a Config; the caller adds the key.
func (w WireConfig) FromWire() Config {
	return Config{Provider: w.Provider, Model: w.Model, BaseURL: w.BaseURL, Timeout: time.Duration(w.TimeoutMS) * time.Millisecond, MaxOutputTokens: w.MaxOutputTokens}
}

// VerdictEntry is a verdict with its key, for transport (a JSON object cannot have struct keys).
type VerdictEntry struct {
	Function int     `json:"function"`
	Problem  int     `json:"problem"`
	Verdict  Verdict `json:"verdict"`
}

func verdictsToWire(m map[ValidateKey]Verdict) []VerdictEntry {
	var out []VerdictEntry
	for k, v := range m {
		out = append(out, VerdictEntry{Function: k.Function, Problem: k.Problem, Verdict: v})
	}
	return out
}

func verdictsFromWire(es []VerdictEntry) map[ValidateKey]Verdict {
	m := make(map[ValidateKey]Verdict, len(es))
	for _, e := range es {
		m[ValidateKey{Function: e.Function, Problem: e.Problem}] = e.Verdict
	}
	return m
}

// DraftVerdictsResult is DraftBatchVerdicts' result, for transport.
type DraftVerdictsResult struct {
	Drafts   map[int]string `json:"drafts"`
	Verdicts []VerdictEntry `json:"verdicts"`
}

// Do runs one call by name on behalf of the Pro program: it decodes the input, makes the call here (no runner is installed in
// that program) and returns the JSON result.
func Do(ctx context.Context, call string, cfg Config, in json.RawMessage) (json.RawMessage, error) {
	switch call {
	case "validate":
		var x ValidateBatchInput
		if err := json.Unmarshal(in, &x); err != nil {
			return nil, err
		}
		m, err := ValidateBatch(ctx, cfg, x, nil)
		if err != nil {
			return nil, err
		}
		return json.Marshal(verdictsToWire(m))
	case "draftbatch":
		var x DraftBatchInput
		if err := json.Unmarshal(in, &x); err != nil {
			return nil, err
		}
		d, err := DraftBatch(ctx, cfg, x, nil)
		if err != nil {
			return nil, err
		}
		return json.Marshal(d)
	case "draftbatch-verdicts":
		var x DraftBatchInput
		if err := json.Unmarshal(in, &x); err != nil {
			return nil, err
		}
		d, v, err := DraftBatchVerdicts(ctx, cfg, x, nil)
		if err != nil {
			return nil, err
		}
		return json.Marshal(DraftVerdictsResult{Drafts: d, Verdicts: verdictsToWire(v)})
	case "review":
		var x ReviewBatchInput
		if err := json.Unmarshal(in, &x); err != nil {
			return nil, err
		}
		s, err := ReviewBatch(ctx, cfg, x, nil)
		if err != nil {
			return nil, err
		}
		return json.Marshal(s)
	case "draft":
		var x DraftInput
		if err := json.Unmarshal(in, &x); err != nil {
			return nil, err
		}
		s, err := Draft(ctx, cfg, x, nil)
		if err != nil {
			return nil, err
		}
		return json.Marshal(s)
	}
	return nil, errors.New("unknown model call " + call)
}
