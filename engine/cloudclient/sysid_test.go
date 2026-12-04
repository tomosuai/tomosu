// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

func envWith(goos, id string) machineEnv {
	return machineEnv{
		GOOS:   goos,
		Getenv: func(string) string { return "" },
		Stat:   func(string) error { return errors.New("none") },
		ReadFile: func(p string) ([]byte, error) {
			if p == "/etc/machine-id" && id != "" {
				return []byte(id + "\n"), nil
			}
			return nil, errors.New("none")
		},
		Run: func(n string, a ...string) ([]byte, error) {
			switch goos {
			case "darwin":
				return []byte(`  | "IOPlatformUUID" = "` + id + `"`), nil
			case "windows":
				return []byte("    MachineGuid    REG_SZ    " + id + "\r\n"), nil
			}
			return nil, errors.New("none")
		},
	}
}

func TestSystemKeySameComputerSameKey(t *testing.T) {
	const id = "4c4c4544-0042-4710-8052-b8c04f4b4c32"
	a, src := systemKeyFor(envWith("linux", id), "install-A")
	b, _ := systemKeyFor(envWith("linux", id), "install-B") // another clone / data folder: another install id
	if src != SystemKeyMachine || a != b {
		t.Fatalf("same computer must give one key: %q %q (%s)", a, b, src)
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(a) {
		t.Errorf("key shape: %q", a)
	}
	if strings.Contains(a, strings.ReplaceAll(id, "-", "")[:12]) {
		t.Error("the key must not contain the machine id")
	}
}

func TestSystemKeyDiffersPerComputerAndSystem(t *testing.T) {
	a, _ := systemKeyFor(envWith("linux", "4c4c4544-0042-4710-8052-b8c04f4b4c32"), "x")
	b, _ := systemKeyFor(envWith("linux", "4c4c4544-0042-4710-8052-b8c04f4b4c33"), "x")
	if a == b {
		t.Error("two computers must not share a key")
	}
	for _, goos := range []string{"darwin", "windows"} {
		k, src := systemKeyFor(envWith(goos, "9A7B1C2D-1111-2222-3333-444455556666"), "x")
		if src != SystemKeyMachine || len(k) != 32 {
			t.Errorf("%s: %q %s", goos, k, src)
		}
	}
}

func TestSystemKeyFallsBack(t *testing.T) {
	good := "4c4c4544-0042-4710-8052-b8c04f4b4c32"
	cases := map[string]machineEnv{
		"no id":       envWith("linux", ""),
		"all zero":    envWith("linux", "00000000-0000-0000-0000-000000000000"),
		"placeholder": envWith("linux", "uninitialized"),
		"unsupported": envWith("plan9", good),
	}
	dock := envWith("linux", good)
	dock.Stat = func(p string) error {
		if p == "/.dockerenv" {
			return nil
		}
		return errors.New("none")
	}
	cases["docker"] = dock
	ci := envWith("linux", good)
	ci.Getenv = func(k string) string {
		if k == "CI" {
			return "true"
		}
		return ""
	}
	cases["ci"] = ci
	k8s := envWith("linux", good)
	k8s.Getenv = func(k string) string {
		if k == "KUBERNETES_SERVICE_HOST" {
			return "10.0.0.1"
		}
		return ""
	}
	cases["kubernetes"] = k8s
	for name, env := range cases {
		if k, src := systemKeyFor(env, "install-id"); k != "install-id" || src != SystemKeyInstall {
			t.Errorf("%s: want the install id, got %q (%s)", name, k, src)
		}
	}
}
