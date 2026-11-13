package main

// The config file: finding it for a command, and the `config` command that
// creates and checks one.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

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
// It returns nil, nil when there is no config to apply.
func loadConfig(flagPath string, required bool, errw io.Writer) (*config.Config, error) {
	path, explicit, err := config.Find(flagPath)
	if err != nil {
		switch {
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
		fmt.Fprintf(errw, "warning: ignoring the config file: %v\n", err)
		return nil, nil
	}
	cfg, err := config.Load(path)
	if err != nil {
		if explicit || required {
			return nil, codeError{code: exitScanError, msg: err.Error()}
		}
		fmt.Fprintf(errw, "warning: ignoring the config file: %v\n", err)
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
		return usageError{fmt.Sprintf("usage: %s config init [--out file] [--force] | %s config check [--config file]", brand.BinaryName, brand.BinaryName)}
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
	dest := fs.String("out", config.DefaultFile, "where to write the config")
	force := fs.Bool("force", false, "overwrite an existing file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return usageError{"usage: config init [--out file] [--force]"}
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
	if _, err := io.WriteString(f, config.Template()); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Fprintf(out, "wrote %s\nNext: set `path:` to the folder to scan, then run `%s scan`.\nThe model fallback is off; see `llm:` in the file to turn it on.\n", *dest, brand.BinaryName)
	return nil
}

// configCheck loads a config and reports whether it is usable.
func configCheck(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("config check", flag.ContinueOnError)
	cf := configFlag(fs)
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
	fmt.Fprintf(out, "%s is OK\n", cfg.File)
	if _, perr := cfg.ScanPath(); perr != nil {
		fmt.Fprintf(out, "note: %v\n", perr)
	}
	if cfg.LLM.Enabled {
		fmt.Fprintf(out, "model fallback: %s\n", cfg.ModelsConfig().Describe())
	} else {
		fmt.Fprintln(out, "model fallback: off")
	}
	return nil
}
