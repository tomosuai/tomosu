// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package rules

import (
	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/ast"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/common/types/ref"
)

// paramInliner replaces params.<name> with the parameter's literal value when
// it is a string, number, bool or list of those. cel-go's constant folding
// does not see through the params constant, so without this every
// `x.matches(params.re)` compiled its regular expression on every evaluation;
// with literals in place, regular expressions are compiled once per check.
type paramInliner struct{ params map[string]any }

func (p paramInliner) Optimize(ctx *cel.OptimizerContext, a *ast.AST) *ast.AST {
	sels := ast.MatchDescendants(ast.NavigateAST(a), func(e ast.NavigableExpr) bool {
		if e.Kind() != ast.SelectKind {
			return false
		}
		s := e.AsSelect()
		if s.IsTestOnly() || s.Operand().Kind() != ast.IdentKind || s.Operand().AsIdent() != "params" {
			return false
		}
		_, ok := p.params[s.FieldName()]
		return ok
	})
	for _, e := range sels {
		if lit := literal(ctx, p.params[e.AsSelect().FieldName()]); lit != nil {
			ctx.UpdateExpr(e, lit)
		}
	}
	return a
}

// literal builds an expression for a scalar or a list of scalars, or nil.
func literal(ctx *cel.OptimizerContext, v any) ast.Expr {
	if l, ok := v.([]any); ok {
		elems := make([]ast.Expr, 0, len(l))
		for _, x := range l {
			e := literal(ctx, x)
			if e == nil {
				return nil
			}
			elems = append(elems, e)
		}
		return ctx.NewList(elems, nil)
	}
	var val ref.Val
	switch x := v.(type) {
	case string:
		val = types.String(x)
	case bool:
		val = types.Bool(x)
	case int:
		val = types.Int(x)
	case int64:
		val = types.Int(x)
	case float64:
		val = types.Double(x)
	default:
		return nil
	}
	return ctx.NewLiteral(val)
}
