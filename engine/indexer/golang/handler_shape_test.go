// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package golang

import (
	"reflect"
	"testing"
)

func TestFunctionResultTypes(t *testing.T) {
	_, sites := index(t, `package shop

import "example.com/api"

func load(id int) (*api.Issue, error) { return nil, nil }

func pair() (n, m int) { return }

func save() error { return nil }

func run() {}
`)
	cases := []struct {
		line    int
		want    []any
		wantErr bool
	}{
		{5, []any{"*api.Issue", "error"}, true},
		{7, []any{"int", "int"}, false},
		{9, []any{"error"}, true},
		{11, []any{}, false},
	}
	for _, c := range cases {
		s := find(sites, "function", c.line)
		if s == nil {
			t.Fatalf("no function on line %d", c.line)
		}
		if got := s["result_types"]; !reflect.DeepEqual(got, c.want) {
			t.Errorf("line %d: result_types = %#v, want %#v", c.line, got, c.want)
		}
		if s["returns_error"] != c.wantErr {
			t.Errorf("line %d: returns_error = %v, want %v", c.line, s["returns_error"], c.wantErr)
		}
	}
}

func TestHandlerReturnKinds(t *testing.T) {
	_, sites := index(t, `package shop

import (
	"errors"
	"example.com/api"
)

func loadIssue(ctx any) *api.Issue {
	if err := fetch(); err != nil {
		return &api.Issue{}
	}
	return nil
}

func save() (int, error) {
	if err := fetch(); err != nil {
		return 0, nil
	}
	if err := fetch(); err != nil {
		return 0, err
	}
	if err := fetch(); err != nil {
		return 0, errors.New("x")
	}
	if err := fetch(); err != nil {
	}
	return 1, nil
}

func stop() {
	if err := fetch(); err != nil {
		return
	}
	run := func() (string, error) {
		if err := fetch(); err != nil {
			return "", nil
		}
		return "ok", nil
	}
	_ = run
}

func names() []string {
	if err := fetch(); err != nil {
		return []string{"x"}
	}
	return nil
}

func fetch() error { return nil }
`)
	cases := []struct {
		line   int
		kinds  []any
		res    int
		retErr bool
	}{
		{9, []any{"zero_value"}, 1, false},
		{16, []any{"nil_error"}, 2, true},
		{19, []any{"err"}, 2, true},
		{22, []any{"err"}, 2, true},
		{25, []any{}, 2, true},
		{31, []any{"bare"}, 0, false},
		{35, []any{"nil_error"}, 2, true}, // the literal's own signature
		{44, []any{"other"}, 1, false},
	}
	for _, c := range cases {
		s := find(sites, "except", c.line)
		if s == nil {
			t.Fatalf("no except site on line %d", c.line)
		}
		if got := s["return_kinds"]; !reflect.DeepEqual(got, c.kinds) {
			t.Errorf("line %d: return_kinds = %#v, want %#v", c.line, got, c.kinds)
		}
		if r, _ := s["fn_result_types"].([]any); len(r) != c.res {
			t.Errorf("line %d: fn_result_types = %v, want %d entries", c.line, r, c.res)
		}
		if s["fn_returns_error"] != c.retErr {
			t.Errorf("line %d: fn_returns_error = %v, want %v", c.line, s["fn_returns_error"], c.retErr)
		}
	}
	if got := find(sites, "except", 9)["zero_values"]; !reflect.DeepEqual(got, []any{"&api.Issue{}"}) {
		t.Errorf("zero_values = %#v, want [&api.Issue{}]", got)
	}
	if got := find(sites, "except", 16)["zero_values"]; !reflect.DeepEqual(got, []any{}) {
		t.Errorf("zero_values = %#v, want [] for a nil_error return", got)
	}
}

func TestHandlerAssignsOuter(t *testing.T) {
	_, sites := index(t, `package shop

type state struct{ msg string }

func probe(s *state) int {
	n := 0
	if err := fetch(); err != nil {
		n = -1
	}
	if err := fetch(); err != nil {
		s.msg = "down"
	}
	if err := fetch(); err != nil {
		m := 2
		m = 3
		_ = m
	}
	if err := fetch(); err != nil {
		var k int
		k++
	}
	return n
}

func fetch() error { return nil }
`)
	for line, want := range map[int]bool{7: true, 10: true, 13: false, 18: false} {
		s := find(sites, "except", line)
		if s == nil {
			t.Fatalf("no except site on line %d", line)
		}
		if s["assigns_outer"] != want {
			t.Errorf("line %d: assigns_outer = %v, want %v", line, s["assigns_outer"], want)
		}
	}
}

func TestHandlerAliasUsedAfterAndGoto(t *testing.T) {
	_, sites := index(t, `package shop

func copyAll(close func()) error {
	err := fetch()
	if err != nil {
		close()
	}
	return err
}

func scoped() error {
	if err := fetch(); err != nil {
	}
	err := fetch()
	return err
}

func jump() error {
	if err := fetch(); err != nil {
		goto fail
	}
	return nil
fail:
	return nil
}

func fetch() error { return nil }
`)
	cases := []struct {
		line            int
		usedAfter, jump bool
	}{
		{5, true, false},
		{12, false, false}, // declared in the if: a later err is another variable
		{19, false, true},
	}
	for _, c := range cases {
		s := find(sites, "except", c.line)
		if s == nil {
			t.Fatalf("no except site on line %d", c.line)
		}
		if s["alias_used_after"] != c.usedAfter || s["has_goto"] != c.jump {
			t.Errorf("line %d: alias_used_after %v has_goto %v, want %v %v", c.line, s["alias_used_after"], s["has_goto"], c.usedAfter, c.jump)
		}
	}
}
