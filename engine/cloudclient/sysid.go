// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package cloudclient

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
)

// The system key names one computer in the learning signals: the same on every clone, user account
// and data folder of that computer, different on every other computer, and the same whether or not anyone is signed
// in. It is a one-way hash of the operating system's own machine id, so the machine id itself never leaves the
// computer and cannot be recovered from the key. It is a label, not a credential: nothing is authorised by it, and
// sign-in, the PRI and the Pro rules keep using the install identity.

// SystemKeySource says where a system key came from.
const (
	SystemKeyMachine = "machine" // hashed from the operating system's machine id
	SystemKeyInstall = "install" // no usable machine id (container, CI, unknown system): the install's random id
)

const systemKeyLabel = "tomosu system key v1"

// machineIDSource reads the raw machine id; replaced in tests.
type machineEnv struct {
	GOOS     string
	Getenv   func(string) string
	ReadFile func(string) ([]byte, error)
	Stat     func(string) error
	Run      func(name string, args ...string) ([]byte, error)
}

func realEnv() machineEnv {
	return machineEnv{
		GOOS:     runtime.GOOS,
		Getenv:   os.Getenv,
		ReadFile: os.ReadFile,
		Stat:     func(p string) error { _, err := os.Stat(p); return err },
		Run:      func(n string, a ...string) ([]byte, error) { return exec.Command(n, a...).Output() },
	}
}

// SystemKey returns the key for the learning signals and where it came from. installID is returned (and the source
// is "install") when this computer has no usable machine id.
func SystemKey(installID string) (key, source string) {
	return systemKeyFor(realEnv(), installID)
}

func systemKeyFor(env machineEnv, installID string) (string, string) {
	if id := machineID(env); id != "" {
		m := hmac.New(sha256.New, []byte(systemKeyLabel))
		m.Write([]byte(id))
		return hex.EncodeToString(m.Sum(nil)[:16]), SystemKeyMachine
	}
	return installID, SystemKeyInstall
}

var (
	uuidRE      = regexp.MustCompile(`(?i)"IOPlatformUUID"\s*=\s*"([0-9a-f-]{8,64})"`)
	machineGUID = regexp.MustCompile(`(?i)MachineGuid\s+REG_SZ\s+([0-9a-f-]{8,64})`)
)

// machineID is the lower-case machine id, or "" when this is a container, a CI runner or the system has no
// usable id (containers and cloned images share one id, so counting them as one system would be wrong).
func machineID(env machineEnv) string {
	if inContainerOrCI(env) {
		return ""
	}
	var id string
	switch env.GOOS {
	case "darwin":
		if out, err := env.Run("ioreg", "-rd1", "-c", "IOPlatformExpertDevice"); err == nil {
			if m := uuidRE.FindSubmatch(out); m != nil {
				id = string(m[1])
			}
		}
	case "linux":
		for _, p := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
			if b, err := env.ReadFile(p); err == nil {
				if id = strings.TrimSpace(string(b)); id != "" {
					break
				}
			}
		}
	case "windows":
		if out, err := env.Run("reg", "query", `HKLM\SOFTWARE\Microsoft\Cryptography`, "/v", "MachineGuid"); err == nil {
			if m := machineGUID.FindSubmatch(out); m != nil {
				id = string(m[1])
			}
		}
	}
	return usableID(id)
}

// usableID rejects empty, all-zero, all-same-character and well-known placeholder ids.
func usableID(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if len(id) < 8 {
		return ""
	}
	if strings.Trim(id, "0-") == "" || strings.Trim(id, "f-") == "" {
		return ""
	}
	for _, bad := range []string{"uninitialized", "unknown", "default", "to be filled", "none"} {
		if strings.Contains(id, bad) {
			return ""
		}
	}
	if strings.Count(id, string(id[0])) == len(id) {
		return ""
	}
	return id
}

func inContainerOrCI(env machineEnv) bool {
	if env.Getenv("KUBERNETES_SERVICE_HOST") != "" || env.Getenv("container") != "" {
		return true
	}
	if v := strings.ToLower(env.Getenv("CI")); v == "true" || v == "1" {
		return true
	}
	if env.Stat("/.dockerenv") == nil || env.Stat("/run/.containerenv") == nil {
		return true
	}
	return false
}
