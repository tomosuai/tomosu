// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// The config file: finding it for a command, and the `config` command that
// creates and checks one.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"text/tabwriter"

	"github.com/tomosuai/tomosu/engine/config"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// configFlag adds the --config flag every command that reads the file takes.
func configFlag(fs *flag.FlagSet) *string {
	return fs.String("config", "", "config file (env "+brand.Env("CONFIG")+"; default ./"+config.DefaultFile+")")
}

// loadConfig finds and loads the config for a command.
//
// required says the command cannot run without a usable file (scan with no
// path given). Then a missing or invalid file is an error that tells the user
// how to set one up. Otherwise a file the user did not name is optional: if
// it is missing the command carries on with flags and defaults, and if it is
// invalid the command warns and carries on, so a stale file never stops a
// command that did not need it. A file the user named with --config or the
// environment must always be valid.
//
// It returns nil, nil when there is no config to apply. When a config or
// environment was found but rejected, it is still nil, nil, and nothing is
// sent to the cloud by this command (see cloudOffReasons): a broken file
// must never turn sharing back on.
func loadConfig(flagPath string, required bool, errw io.Writer) (*config.Config, error) {
	setConfigRejected("")
	path, explicit, err := config.Find(flagPath)
	if err != nil {
		switch {
		case errors.Is(err, config.ErrNotFound) && config.EnvConfigured():
			// No file, but settings in .env or the environment: use those.
			wd, _ := os.Getwd()
			cfg, eerr := config.FromEnvironment(wd)
			if eerr != nil {
				if required {
					return nil, codeError{code: exitScanError, msg: "environment settings: " + eerr.Error()}
				}
				fmt.Fprintf(errw, "warning: ignoring environment settings: %v (nothing is sent to %s cloud until this is fixed)\n", eerr, brand.DisplayName)
				setConfigRejected(eerr.Error())
				return nil, nil
			}
			return cfg, nil
		case errors.Is(err, config.ErrNotFound):
			if required {
				return nil, codeError{code: exitScanError, msg: fmt.Sprintf(
					"No path given and no %s found.\nCreate one with `%s config init` and set `path:` in it, or give a path: `%s scan <path>`.",
					config.DefaultFile, brand.BinaryName, brand.BinaryName)}
			}
			return nil, nil
		case explicit || required:
			return nil, codeError{code: exitScanError, msg: err.Error()}
		}
		fmt.Fprintf(errw, "warning: ignoring the config file: %v (nothing is sent to %s cloud until this is fixed)\n", err, brand.DisplayName)
		setConfigRejected(err.Error())
		return nil, nil
	}
	cfg, err := config.Load(path)
	if err != nil {
		if explicit || required {
			return nil, codeError{code: exitScanError, msg: err.Error()}
		}
		fmt.Fprintf(errw, "warning: ignoring the config file: %v (nothing is sent to %s cloud until this is fixed)\n", err, brand.DisplayName)
		setConfigRejected(err.Error())
		return nil, nil
	}
	for _, w := range cfg.Warnings {
		fmt.Fprintf(errw, "warning: %s\n", w)
	}
	return cfg, nil
}

// findingConfig applies the config to a command that looks one finding up in
// a checkout (explain, fix accept, fix reject, fix draft), so it computes the
// same finding ids as `scan` does from the same file. It returns the folder
// the config names when the command was given no path, or "" otherwise, and
// the config itself (nil when there is none). skipRepo leaves the repository
// name alone, for a command that takes it from a running engine instead.
func findingConfig(fs *flag.FlagSet, configPath string, havePath, skipRepo bool, errw io.Writer) (*config.Config, string, error) {
	cfg, err := loadConfig(configPath, false, errw)
	if err != nil || cfg == nil {
		return nil, "", err
	}
	var settings []config.Setting
	for _, s := range cfg.FindingSettings() {
		if skipRepo && s.Flag == "repo" {
			continue
		}
		settings = append(settings, s)
	}
	if err := config.Overlay(fs, cfg.File, settings); err != nil {
		return nil, "", codeError{code: exitScanError, msg: err.Error()}
	}
	if havePath || cfg.Path == "" {
		return cfg, "", nil
	}
	root, err := cfg.ScanPath()
	if err != nil {
		return nil, "", codeError{code: exitScanError, msg: err.Error()}
	}
	return cfg, root, nil
}

// runConfig handles `config init` and `config check`.
func runConfig(args []string, out, errw io.Writer) error {
	if len(args) == 0 {
		return usageError{fmt.Sprintf("usage: %s config init [--env] [--out file] [--force] | %s config check [--config file] [--all]", brand.BinaryName, brand.BinaryName)}
	}
	switch args[0] {
	case "init":
		return configInit(args[1:], out)
	case "check":
		return configCheck(args[1:], out, errw)
	}
	return usageError{fmt.Sprintf("unknown config command %q; use init or check", args[0])}
}

// configInit writes the commented example config. The file may later hold an
// API key, so it is created readable by its owner only, and an existing file
// is never overwritten unless --force is given.
func configInit(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("config init", flag.ContinueOnError)
	dest := fs.String("out", "", "where to write the file (default ./"+config.DefaultFile+", or ./.env.example with --env)")
	force := fs.Bool("force", false, "overwrite an existing file")
	asEnv := fs.Bool("env", false, "write a commented .env.example listing every environment variable instead")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return usageError{"usage: config init [--env] [--out file] [--force]"}
	}
	content := config.Template()
	if *asEnv {
		content = config.EnvExample()
		if *dest == "" {
			*dest = ".env.example"
		}
	} else if *dest == "" {
		*dest = config.DefaultFile
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if *force {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(*dest, flags, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return codeError{code: exitScanError, msg: fmt.Sprintf("%s already exists; edit it, or pass --force to replace it with a fresh example", *dest)}
		}
		return err
	}
	if _, err := io.WriteString(f, content); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if *asEnv {
		fmt.Fprintf(out, "wrote %s\nNext: copy it to .env (kept out of git), uncomment the settings you need, then run `%s config check`.\n", *dest, brand.BinaryName)
		return nil
	}
	fmt.Fprintf(out, "wrote %s\nNext: set `path:` to the folder to scan, then run `%s scan`.\nThe model fallback is off; see `llm:` in the file to turn it on.\n", *dest, brand.BinaryName)
	return nil
}

// configCheck loads a config and reports whether it is usable.
func configCheck(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("config check", flag.ContinueOnError)
	cf := configFlag(fs)
	all := fs.Bool("all", false, "list every setting, not only those that differ from the default")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := loadConfig(*cf, true, errw)
	if err != nil {
		// loadConfig words the missing-file case for `scan`; say it for this command.
		var ce codeError
		if errors.As(err, &ce) && *cf == "" {
			if _, _, ferr := config.Find(""); errors.Is(ferr, config.ErrNotFound) {
				return codeError{code: exitScanError, msg: fmt.Sprintf("no %s found; create one with `%s config init`", config.DefaultFile, brand.BinaryName)}
			}
		}
		return err
	}
	if cfg.File == "(environment)" {
		fmt.Fprintln(out, "no config file; the settings from the environment and .env are OK")
	} else {
		fmt.Fprintf(out, "%s is OK\n", cfg.File)
	}
	if _, perr := cfg.ScanPath(); perr != nil && cfg.File != "(environment)" {
		fmt.Fprintf(out, "note: %v\n", perr)
	}
	if cfg.LLM.Enabled {
		fmt.Fprintf(out, "model fallback: %s\n", cfg.ModelsConfig().Describe())
	} else {
		fmt.Fprintln(out, "model fallback: off")
	}
	printSettings(out, cfg, *all)
	if p := config.DotEnvPath(); p != "" && gitTracked(p) {
		fmt.Fprintf(errw, "warning: %s is tracked by git and may hold secrets; run `git rm --cached %s` and add it to .gitignore\n", p, filepath.Base(p))
	}
	return nil
}

// printSettings lists the effective settings and where each came from
// (command-line flags are per command, so they are not shown here).
// Secrets are masked.
func printSettings(out io.Writer, cfg *config.Config, all bool) {
	if p := config.DotEnvPath(); p != "" {
		fmt.Fprintf(out, "env file: %s\n", p)
	}
	fmt.Fprintln(out, "settings (precedence: flag > environment > .env > config file > default):")
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, s := range cfg.Settings() {
		if !all && s.Source == "default" {
			continue
		}
		val := s.Value
		if val == "" {
			val = "(empty)"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", s.Key, val, s.Source)
	}
	tw.Flush()
	if !all {
		fmt.Fprintf(out, "(`%s config check --all` lists every setting and its variable)\n", brand.BinaryName)
	}
}

// gitTracked reports whether git tracks the file. Any failure (no git, not a
// repository) counts as not tracked.
func gitTracked(path string) bool {
	cmd := exec.Command("git", "-C", filepath.Dir(path), "ls-files", "--error-unmatch", filepath.Base(path))
	return cmd.Run() == nil
}
