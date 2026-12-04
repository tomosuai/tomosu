// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

// `fix accept` for a finding the rules cannot fix with a template.
//
// When the user has configured their own model, accepting such a finding asks
// that model for a fix, verifies it like a template fix, shows the patch and
// writes it into the checkout only after the person confirms. Nothing is
// written without that confirmation, a draft is always labeled AI-drafted and
// unverified, and a model that is not configured is never contacted.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/models"
	"github.com/tomosuai/tomosu/engine/rules"
)

// confirmInput, when set, is read for the answer to the confirmation prompt
// instead of the terminal. Tests set it; nothing else does.
var confirmInput io.Reader

// confirmReader returns where to read the confirmation from, and false when
// there is nobody to ask: standard input is a pipe or a file, or /dev/null
// (which is a character device too, but cannot answer).
func confirmReader() (io.Reader, bool) {
	if confirmInput != nil {
		return confirmInput, true
	}
	st, err := os.Stdin.Stat()
	if err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return nil, false
	}
	if null, err := os.Stat(os.DevNull); err == nil && os.SameFile(st, null) {
		return nil, false
	}
	return os.Stdin, true
}

// acceptOptions are the flags of `fix accept` that matter here.
type acceptOptions struct {
	dryRun bool // show the draft, write nothing
	yes    bool // the person has reviewed the draft and confirms in advance
}

// acceptDraft drafts, verifies and (after confirmation) writes a model's fix
// for f. It reports whether the file was changed; a dry run or a "no" is not
// an error and changes nothing.
func acceptDraft(ctx context.Context, out, errw io.Writer, ls *localScan, f *finding.Finding, mc models.Config, o acceptOptions) (bool, error) {
	if err := mc.Validate(); err != nil {
		return false, codeError{code: exitScanError, msg: "the model is turned on but cannot be used: " + err.Error() + " (pass --no-model to skip it)"}
	}
	c := ls.checks()[f.CheckID]
	if c == nil {
		return false, fmt.Errorf("check %s is not in the loaded rules", f.CheckID)
	}
	ev, err := rules.NewEvaluator(rules.DefaultLimits)
	if err != nil {
		return false, err
	}
	d, err := draftForFinding(ctx, draftArgs{
		cfg: mc, ev: ev, check: c, category: ls.src.category(c.Category), idx: ls.idx, root: ls.root, fd: f,
	}, func() {
		fmt.Fprintf(errw, "no drop-in fix exists for this one, so asking %s for a fix (only the function and the file's imports are sent, with likely secrets hidden)...\n", mc.Describe())
	})
	if err != nil {
		return false, err
	}
	status := "Nothing has been applied yet."
	printDraft(out, f.ID, c.Name, mc, d, status)
	if o.dryRun {
		fmt.Fprintln(out, "\n(dry run: nothing written)")
		return false, nil
	}
	if !o.yes {
		in, ok := confirmReader()
		if !ok {
			return false, codeError{code: exitScanError, msg: "this change is AI-drafted, so it is written only after you confirm it. Run the command in a terminal, or review the patch above and pass --yes"}
		}
		fmt.Fprintf(out, "\nWrite this change to %s? [y/N] ", d.Path)
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			fmt.Fprintln(out, "not applied; nothing was changed")
			return false, nil
		}
	}
	if err := writeIfUnchanged(d.Path, d.Source, d.NewSource); err != nil {
		return false, err
	}
	fmt.Fprintf(out, "\napplied to %s. It is AI-drafted and unverified: review it with `git diff`, run your tests, then commit.\n", d.Path)
	return true, nil
}

// writeIfUnchanged replaces the file with newSrc, but only if it still holds
// exactly the content the change was computed from.
func writeIfUnchanged(path string, original, newSrc []byte) error {
	cur, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if string(cur) != string(original) {
		return errors.New("the file changed since the draft was made; nothing was written, run the command again")
	}
	return writeAtomic(path, newSrc)
}

// writeAtomic writes data to path through a temporary file and a rename, so a
// reader never sees a half-written file. The file keeps its permissions.
func writeAtomic(path string, data []byte) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp := path + ".tmp-fix"
	if err := os.WriteFile(tmp, data, st.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
