// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ruletest

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/google/cel-go/cel"
	celast "github.com/google/cel-go/common/ast"

	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/indexer"
	"github.com/tomosuai/tomosu/engine/rules"
)

// The rules contract: a rule may only read facts the indexer (or, for a
// runtime signal, the context graph) really produces for the languages and
// the kind of site it targets. A condition that reads a fact that is never
// there fails to evaluate on every site, which the engine counts as an error
// and never reports: the rule is silently dead. Example tests catch this only
// on the branches their examples reach; the contract checks every branch, in
// every language a rule is scoped to.
//
// Pre-merge facts are learned from code: every rule example and every file
// under the fact samples folder is indexed, and the registry records which
// facts each language gives each kind of site. A fact that only appears in
// unusual code gets a sample file there, so the registry, the samples and
// the indexer stay one thing. Runtime facts come from graph.RuntimeFacts,
// which a graph test keeps equal to what the graph gives.

// FactRegistry records, per language, which facts each kind of site carries
// and which facts files carry.
type FactRegistry struct {
	// Site maps language → site kind → fact name.
	Site map[string]map[string]map[string]bool
	// Code maps language → file fact name.
	Code map[string]map[string]bool
	// Files counts the files indexed per language.
	Files map[string]int
	// Optional are file facts given only sometimes (a project's manifest
	// facts): present in the registry, but a rule must test for them.
	Optional map[string]bool
}

func (r *FactRegistry) add(lang string, f indexer.File) {
	if r.Site[lang] == nil {
		r.Site[lang] = map[string]map[string]bool{}
		r.Code[lang] = map[string]bool{}
	}
	r.Files[lang]++
	if indexer.Ecosystem(lang) != "" {
		for _, k := range indexer.ProjectFacts {
			r.Code[lang][k] = true
		}
	}
	for k := range f.Facts {
		r.Code[lang][k] = true
	}
	for _, s := range f.Sites {
		if r.Site[lang][s.Kind] == nil {
			r.Site[lang][s.Kind] = map[string]bool{}
		}
		for k := range s.Facts {
			r.Site[lang][s.Kind][k] = true
		}
	}
}

// Facts lists the facts of one language and site kind, sorted.
func (r *FactRegistry) Facts(lang, kind string) []string {
	var out []string
	for k := range r.Site[lang][kind] {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Kinds lists the site kinds seen for a language, sorted.
func (r *FactRegistry) Kinds(lang string) []string {
	var out []string
	for k := range r.Site[lang] {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Languages lists the languages indexed, sorted.
func (r *FactRegistry) Languages() []string {
	var out []string
	for k := range r.Site {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// BuildRegistry indexes every source file under roots. A file inside a rule's
// tests folder is indexed under the path its example declares (the part
// after tests/positive/, tests/negative/ or tests/fixes/), as the example
// tests do, so path-driven facts (a migration, a route file) are learned too.
func BuildRegistry(roots ...string) (*FactRegistry, error) {
	reg := &FactRegistry{Site: map[string]map[string]map[string]bool{}, Code: map[string]map[string]bool{}, Files: map[string]int{},
		Optional: map[string]bool{}}
	for _, k := range indexer.ProjectFacts {
		reg.Optional[k] = true
	}
	ixs := map[string]indexer.Language{}
	defer func() {
		for _, ix := range ixs {
			ix.Close()
		}
	}()
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			ext := filepath.Ext(p)
			if !isSource(ext) {
				return nil
			}
			lang, ok := indexer.ForExtension(ext)
			if !ok {
				return nil
			}
			ix := ixs[lang]
			if ix == nil {
				if ix, err = indexer.New(lang); err != nil {
					return err
				}
				ixs[lang] = ix
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			f, err := ix.Index(examplePath(root, p), src)
			if err != nil {
				return nil // a file the indexer cannot read teaches nothing
			}
			one := &indexer.Index{Files: []indexer.File{f}}
			indexer.LinkCalls(one)
			reg.add(lang, one.Files[0])
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return reg, nil
}

func isSource(ext string) bool {
	for _, e := range SourceExtensions {
		if strings.EqualFold(e, ext) {
			return true
		}
	}
	return false
}

// examplePath is the path a file is indexed under: for a rule example, the
// path after its tests/<kind>/ folder; otherwise the path under root.
func examplePath(root, p string) string {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		rel = filepath.Base(p)
	}
	rel = filepath.ToSlash(rel)
	for _, sub := range []string{"/tests/positive/", "/tests/negative/", "/tests/fixes/"} {
		if i := strings.LastIndex("/"+rel, sub); i >= 0 {
			return ("/" + rel)[i+len(sub):]
		}
	}
	return rel
}

// FactRef is one fact a rule reads.
type FactRef struct {
	Var, Name string
	// Guarded is true when the rule tests for the fact with has() somewhere,
	// so it is allowed to be missing in some of its languages.
	Guarded bool
}

// References lists the facts a CEL expression reads: site.<name>,
// code.<name> and runtime.<name>, with whether each is tested with has().
func References(expr string) ([]FactRef, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, nil
	}
	env, err := cel.NewEnv(
		cel.Variable("site", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("code", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("runtime", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("params", cel.MapType(cel.StringType, cel.DynType)),
	)
	if err != nil {
		return nil, err
	}
	a, iss := env.Parse(expr)
	if iss != nil && iss.Err() != nil {
		return nil, iss.Err()
	}
	found := map[string]*FactRef{}
	var order []string
	var walk func(e celast.Expr)
	walk = func(e celast.Expr) {
		if e == nil {
			return
		}
		switch e.Kind() {
		case celast.SelectKind:
			s := e.AsSelect()
			if op := s.Operand(); op.Kind() == celast.IdentKind {
				switch v := op.AsIdent(); v {
				case "site", "code", "runtime":
					key := v + "." + s.FieldName()
					if found[key] == nil {
						found[key] = &FactRef{Var: v, Name: s.FieldName()}
						order = append(order, key)
					}
					if s.IsTestOnly() {
						found[key].Guarded = true
					}
				}
			}
			walk(s.Operand())
		case celast.CallKind:
			c := e.AsCall()
			if c.IsMemberFunction() {
				walk(c.Target())
			}
			for _, a := range c.Args() {
				walk(a)
			}
		case celast.ListKind:
			for _, x := range e.AsList().Elements() {
				walk(x)
			}
		case celast.MapKind:
			for _, en := range e.AsMap().Entries() {
				m := en.AsMapEntry()
				walk(m.Key())
				walk(m.Value())
			}
		case celast.ComprehensionKind:
			c := e.AsComprehension()
			walk(c.IterRange())
			walk(c.AccuInit())
			walk(c.LoopCondition())
			walk(c.LoopStep())
			walk(c.Result())
		}
	}
	walk(a.NativeRep().Expr())
	out := make([]FactRef, 0, len(order))
	for _, k := range order {
		out = append(out, *found[k])
	}
	return out, nil
}

// ContractProblem is one fact a rule reads that is never there.
type ContractProblem struct {
	Check, Fact, Detail string
}

func (p ContractProblem) String() string {
	return fmt.Sprintf("%s: %s %s", p.Check, p.Fact, p.Detail)
}

// Contract checks every implemented check in set against the registry.
func Contract(set *rules.Set, reg *FactRegistry) []ContractProblem {
	var out []ContractProblem
	for _, c := range set.Sorted() {
		if !c.Implemented() || c.Detect.Analyzer != "cel" {
			continue
		}
		var refs []FactRef
		for _, expr := range []string{c.Detect.Condition, c.Detect.Applies} {
			rs, err := References(expr)
			if err != nil {
				out = append(out, ContractProblem{c.ID, "condition", "does not parse: " + err.Error()})
				continue
			}
			refs = append(refs, rs...)
		}
		refs = mergeRefs(refs)
		if c.Kind == rules.KindRuntime {
			out = append(out, runtimeContract(c, refs)...)
		} else {
			out = append(out, premergeContract(c, refs, reg)...)
		}
	}
	return out
}

func mergeRefs(refs []FactRef) []FactRef {
	by := map[string]int{}
	var out []FactRef
	for _, r := range refs {
		k := r.Var + "." + r.Name
		if i, ok := by[k]; ok {
			out[i].Guarded = out[i].Guarded || r.Guarded
			continue
		}
		by[k] = len(out)
		out = append(out, r)
	}
	return out
}

func runtimeContract(c *rules.Check, refs []FactRef) []ContractProblem {
	var out []ContractProblem
	keys, known := graph.RuntimeFacts[c.Detect.Target]
	if !known {
		return []ContractProblem{{c.ID, "target", fmt.Sprintf("%q is not a runtime target (endpoint, call, log, service, metric)", c.Detect.Target)}}
	}
	have := map[string]bool{}
	for _, k := range keys {
		have[k] = true
	}
	code := map[string]bool{}
	for _, k := range graph.RuntimeCodeFacts {
		code[k] = true
	}
	for _, r := range refs {
		ok := (r.Var == "runtime" && have[r.Name]) || (r.Var == "code" && code[r.Name])
		if !ok {
			out = append(out, ContractProblem{c.ID, r.Var + "." + r.Name, fmt.Sprintf("is never given to runtime %s signals", c.Detect.Target)})
		}
	}
	return out
}

func premergeContract(c *rules.Check, refs []FactRef, reg *FactRegistry) []ContractProblem {
	var out []ContractProblem
	langs := c.Scope.Languages
	if len(langs) == 0 {
		langs = reg.Languages()
	}
	// Only languages with an indexer can be checked; a rule scoped to one
	// without (Java today) cannot be checked or run and is reported once.
	var checked []string
	for _, l := range langs {
		if _, ok := reg.Site[l]; ok {
			checked = append(checked, l)
		} else if _, ok := indexer.ExtensionFor(l); ok {
			out = append(out, ContractProblem{c.ID, "scope", fmt.Sprintf("has no %s samples to check against; add an example in %s", l, l)})
		}
	}
	has := func(r FactRef, lang string) bool {
		switch r.Var {
		case "site":
			if c.Detect.Target != "" {
				return reg.Site[lang][c.Detect.Target][r.Name]
			}
			for _, kind := range reg.Site[lang] {
				if kind[r.Name] {
					return true
				}
			}
			return false
		case "code":
			return reg.Code[lang][r.Name]
		}
		return false
	}
	// A project fact may be missing in any repository, so it must be tested
	// for: has() on it, or on another project fact read alongside it.
	projectGuard := false
	for _, r := range refs {
		if r.Var == "code" && r.Guarded && reg.Optional[r.Name] {
			projectGuard = true
		}
	}
	for _, r := range refs {
		if r.Var == "code" && reg.Optional[r.Name] && !projectGuard {
			out = append(out, ContractProblem{c.ID, "code." + r.Name, "is there only when the repository has a manifest; test it with has()"})
			continue
		}
		var missing []string
		for _, l := range checked {
			if !has(r, l) {
				missing = append(missing, l)
			}
		}
		where := "sites"
		if c.Detect.Target != "" {
			where = c.Detect.Target + " sites"
		}
		switch {
		case r.Var == "runtime":
			out = append(out, ContractProblem{c.ID, "runtime." + r.Name, "is only given to runtime signals, not pre-merge checks"})
		case len(missing) == 0 || len(checked) == 0:
		case !r.Guarded:
			out = append(out, ContractProblem{c.ID, r.Var + "." + r.Name, fmt.Sprintf("is never given to %s %s (test it with has() or narrow the rule's languages)", strings.Join(missing, ", "), where)})
		case len(missing) == len(checked):
			out = append(out, ContractProblem{c.ID, r.Var + "." + r.Name, fmt.Sprintf("is never given to %s in any of its languages (%s)", where, strings.Join(checked, ", "))})
		}
	}
	return out
}
