// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package config

// Changing settings from the UI: validate a set of changes against the
// current config, then write plain settings into config.yaml (keeping its
// comments) and secrets into .env (readable by its owner only).

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Keys lists every settable key, in display order.
func Keys() []string {
	out := make([]string, len(envKeys))
	for i, k := range envKeys {
		out[i] = k.key
	}
	return out
}

// Known reports whether key is a setting.
func Known(key string) bool {
	for _, k := range envKeys {
		if k.key == key {
			return true
		}
	}
	return false
}

// Set changes one setting on c, parsing value as that setting's type.
func (c *Config) Set(key, value string) error {
	for _, k := range envKeys {
		if k.key == key {
			if err := k.set(c, value); err != nil {
				return fmt.Errorf("%s: %v", key, err)
			}
			return nil
		}
	}
	return fmt.Errorf("unknown setting %q", key)
}

// Check validates c as a command would before using it, without changing it.
func (c *Config) Check() error {
	cp := *c
	cp.Exclude = append([]string(nil), c.Exclude...)
	cp.Run.Sources = append([]string(nil), c.Run.Sources...)
	if cp.Version == 0 {
		cp.Version = Version
	}
	if err := cp.validate(); err != nil {
		return err
	}
	return cp.resolve()
}

// Default is the config used when there is no file and no variable.
func Default(dir string) *Config {
	c := &Config{Version: Version, Dir: dir}
	_ = c.resolve()
	return c
}

// SaveFile writes plain (non-secret) settings into a config file, creating
// it when needed. Comments and the order of existing keys are kept.
func SaveFile(path string, changes map[string]string) error {
	var doc yaml.Node
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		b = []byte(fmt.Sprintf("version: %d\n", Version))
	case err != nil:
		return err
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return fmt.Errorf("%s: %v", path, err)
	}
	if len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	root := doc.Content[0]
	for key, value := range changes {
		if secretKeys[key] {
			return fmt.Errorf("%s is a secret and is saved to .env, not %s", key, filepath.Base(path))
		}
		setNode(root, strings.Split(key, "."), valueNode(key, value))
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	return writeAtomic(path, out.Bytes(), 0o600)
}

var listKeys = map[string]bool{"exclude": true, "index.services": true, "run.sources": true, "run.admins": true, "run.console_hosts": true, "llm.runtime_signals": true}

func valueNode(key, value string) *yaml.Node {
	if listKeys[key] {
		n := &yaml.Node{Kind: yaml.SequenceNode}
		for _, v := range listVal(value) {
			n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: v})
		}
		return n
	}
	n := &yaml.Node{Kind: yaml.ScalarNode, Value: value}
	if strings.Contains(value, "\n") {
		n.Style = yaml.LiteralStyle
	}
	if value == "" {
		n.Tag, n.Style = "!!str", yaml.DoubleQuotedStyle
	}
	return n
}

func setNode(m *yaml.Node, path []string, v *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == path[0] {
			if len(path) == 1 {
				v.HeadComment, v.LineComment = m.Content[i+1].HeadComment, m.Content[i+1].LineComment
				m.Content[i+1] = v
				return
			}
			if m.Content[i+1].Kind != yaml.MappingNode {
				m.Content[i+1] = &yaml.Node{Kind: yaml.MappingNode}
			}
			setNode(m.Content[i+1], path[1:], v)
			return
		}
	}
	k := &yaml.Node{Kind: yaml.ScalarNode, Value: path[0]}
	if len(path) == 1 {
		m.Content = append(m.Content, k, v)
		return
	}
	child := &yaml.Node{Kind: yaml.MappingNode}
	m.Content = append(m.Content, k, child)
	setNode(child, path[1:], v)
}

// SaveDotEnv sets variables in a .env file (created readable by its owner
// only), replacing existing lines for the same variables.
func SaveDotEnv(path string, vars map[string]string) error {
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(b) == 0 {
		lines = nil
	}
	done := map[string]bool{}
	for i, l := range lines {
		t := strings.TrimPrefix(strings.TrimSpace(l), "export ")
		k, _, ok := strings.Cut(t, "=")
		if v, want := vars[strings.TrimSpace(k)]; ok && want {
			lines[i] = strings.TrimSpace(k) + "=" + quoteEnv(v)
			done[strings.TrimSpace(k)] = true
		}
	}
	for k, v := range vars {
		if !done[k] {
			lines = append(lines, k+"="+quoteEnv(v))
		}
	}
	return writeAtomic(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

func quoteEnv(v string) string {
	if v == "" || strings.ContainsAny(v, " #'\"\\\n") {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(v) + `"`
	}
	return v
}

func writeAtomic(path string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
