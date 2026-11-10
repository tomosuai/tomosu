// Package ruletest runs a check against its positive and negative examples.
//
// Layout for a check under development:
//
//	<dir>/check.yaml              one or more checks in the full format
//	<dir>/tests/positive/*.json   facts that MUST match
//	<dir>/tests/negative/*.json   facts that must NOT match
//
// Each test file is a rules.Facts object, optionally with "check": "<id>" when
// check.yaml holds several checks. Python source examples are added once the
// code indexer exists (milestone 2).
package ruletest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/rules"
)

// Case is one example.
type Case struct {
	rules.Facts
	Check string `json:"check,omitempty"`
}

// Result is the outcome of one example.
type Result struct {
	Dir, File, CheckID string
	Want, Got          bool
	Err                error
}

// OK reports whether the example passed.
func (r Result) OK() bool { return r.Err == nil && r.Want == r.Got }

func (r Result) String() string {
	status := "PASS"
	if !r.OK() {
		status = "FAIL"
	}
	msg := fmt.Sprintf("%s %s %s", status, r.CheckID, filepath.Join(r.Dir, r.File))
	switch {
	case r.Err != nil:
		msg += ": " + r.Err.Error()
	case !r.OK() && r.Want:
		msg += ": expected a match, got none"
	case !r.OK():
		msg += ": expected no match, but the check fired"
	}
	return msg
}

// Discover returns every directory under roots that contains a tests/ folder.
func Discover(roots ...string) ([]string, error) {
	var dirs []string
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "tests" {
				dirs = append(dirs, filepath.Dir(p))
				return filepath.SkipDir
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(dirs)
	return dirs, nil
}

// Run tests every check directory. Requirements enforced for each implemented check:
// it compiles within limits and has at least one positive and one negative example.
func Run(ctx context.Context, ev *rules.Evaluator, dirs ...string) ([]Result, error) {
	var out []Result
	for _, dir := range dirs {
		set, err := rules.LoadPaths(filepath.Join(dir, "check.yaml"))
		if err != nil {
			return nil, err
		}
		checks := set.Sorted()
		if len(checks) == 0 {
			return nil, fmt.Errorf("%s: check.yaml has no checks", dir)
		}
		counts := map[string][2]int{}
		for _, want := range []bool{true, false} {
			sub := "negative"
			if want {
				sub = "positive"
			}
			files, _ := filepath.Glob(filepath.Join(dir, "tests", sub, "*.json"))
			sort.Strings(files)
			for _, f := range files {
				r := Result{Dir: dir, File: filepath.Join("tests", sub, filepath.Base(f)), Want: want}
				var tc Case
				b, err := os.ReadFile(f)
				if err == nil {
					dec := json.NewDecoder(strings.NewReader(string(b)))
					dec.DisallowUnknownFields()
					err = dec.Decode(&tc)
				}
				c := checks[0]
				if tc.Check != "" {
					c = set.Checks[tc.Check]
					if c == nil {
						err = fmt.Errorf("unknown check %q", tc.Check)
					}
				}
				if err != nil {
					r.Err = err
					out = append(out, r)
					continue
				}
				r.CheckID = c.ID
				m, err := ev.Eval(ctx, c, tc.Facts)
				r.Got, r.Err = m.Matched, err
				out = append(out, r)
				n := counts[c.ID]
				if want {
					n[0]++
				} else {
					n[1]++
				}
				counts[c.ID] = n
			}
		}
		for _, c := range checks {
			if !c.Implemented() {
				continue
			}
			if err := ev.Compile(c); err != nil {
				out = append(out, Result{Dir: dir, File: "check.yaml", CheckID: c.ID, Want: true, Err: err})
				continue
			}
			n := counts[c.ID]
			if n[0] == 0 || n[1] == 0 {
				out = append(out, Result{Dir: dir, File: "tests/", CheckID: c.ID, Want: true,
					Err: errors.New("every check needs at least one positive and one negative example")})
			}
		}
	}
	return out, nil
}
