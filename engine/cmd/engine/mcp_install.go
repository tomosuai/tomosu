// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// mcpClientFile is where an assistant keeps its MCP servers, and the key
// they sit under ("mcpServers", or "servers" for VS Code).
func mcpClientFile(client string, global bool) (path, key string) {
	home, _ := os.UserHomeDir()
	switch client {
	case "claude-code":
		if global {
			return filepath.Join(home, ".claude.json"), "mcpServers"
		}
		return ".mcp.json", "mcpServers"
	case "claude-desktop":
		switch runtime.GOOS {
		case "darwin":
			return filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json"), "mcpServers"
		case "windows":
			return filepath.Join(firstNonEmpty(os.Getenv("APPDATA"), filepath.Join(home, "AppData", "Roaming")), "Claude", "claude_desktop_config.json"), "mcpServers"
		}
		return filepath.Join(home, ".config", "Claude", "claude_desktop_config.json"), "mcpServers"
	case "cursor":
		if global {
			return filepath.Join(home, ".cursor", "mcp.json"), "mcpServers"
		}
		return filepath.Join(".cursor", "mcp.json"), "mcpServers"
	case "vscode":
		return filepath.Join(".vscode", "mcp.json"), "servers"
	}
	return "", ""
}

// mergeMCPConfig adds or replaces one server in a settings file, keeping
// everything else in it. The file is written whole to a temporary name
// and renamed, so an assistant reading it never sees half a file.
func mergeMCPConfig(path, key, name string, server map[string]any) error {
	doc := map[string]any{}
	b, err := os.ReadFile(path)
	switch {
	case err == nil && len(bytes.TrimSpace(b)) > 0:
		if err := json.Unmarshal(b, &doc); err != nil {
			return fmt.Errorf("%s is not valid JSON, so it was left alone: %w", path, err)
		}
	case err != nil && !os.IsNotExist(err):
		return err
	}
	servers, _ := doc[key].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	if key == "servers" { // VS Code says how to start it
		s := map[string]any{"type": "stdio"}
		for k, v := range server {
			s[k] = v
		}
		server = s
	}
	servers[name] = server
	doc[key] = servers
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	mode := os.FileMode(0o644)
	if _, hasEnv := server["env"]; hasEnv {
		mode = 0o600 // it holds a key
	}
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
		if _, hasEnv := server["env"]; hasEnv {
			mode &^= 0o077
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(out, '\n'), mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// createEngineKey creates an access key on a running engine, as
// `keys create --engine URL` does, and returns its secret.
func createEngineKey(engine, name, scope string) (string, error) {
	var out, errw bytes.Buffer
	if err := run([]string{"keys", "create", "--name", name, "--scope", scope, "--json", "--engine", engine}, &out, &errw); err != nil {
		return "", fmt.Errorf("%v %s", err, strings.TrimSpace(errw.String()))
	}
	var k struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(out.Bytes(), &k); err == nil && k.Key != "" {
		return k.Key, nil
	}
	// Older engines answer in text: the key is the first line.
	if line, _, _ := strings.Cut(strings.TrimSpace(out.String()), "\n"); line != "" && !strings.Contains(line, " ") {
		return line, nil
	}
	return "", fmt.Errorf("the engine did not return a key")
}
