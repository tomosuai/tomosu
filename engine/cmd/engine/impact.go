// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"fmt"
	"sort"

	"github.com/tomosuai/tomosu/engine/archmap"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/models"
)

// maxImpactFindings is how many findings one explanation covers, most severe
// first; the page places all of them on the diagram either way.
const maxImpactFindings = 40

// explain asks the model what the findings mean for the scanned system, in one
// request under the run's own budget. Without an answer the page explains the
// findings in the rules' own words, so nothing here is an error.
func (s *llmStage) explain(ctx context.Context, fs []finding.Finding) {
	in, ids := impactInput(s.arch, fs, func(f finding.Finding) string {
		if c := s.checks[f.CheckID]; c != nil {
			return c.Name
		}
		return finding.FallbackName(f)
	})
	if len(in.Findings) == 0 {
		return
	}
	system, user := models.ImpactPrompt(in, &models.Redactor{})
	est := models.EstimateTokens(system + user)
	if est > s.cfg.LLM.MaxBatchTokens {
		fmt.Fprintln(s.errw, "note: the architecture explanation is too large for llm.max_batch_tokens and was skipped")
		return
	}
	kept, _, _ := budgeted(s, [][]int{{est}}, func(n int) int { return n }, 0)
	if len(kept) == 0 {
		return
	}
	fmt.Fprintf(s.errw, "note: model assist, explaining %d finding(s) on the system's architecture. Making 1 request with component names and finding descriptions, no code.\n", len(in.Findings))
	claims, err := models.Impact(ctx, s.mc, in, nil)
	if err != nil {
		fmt.Fprintf(s.errw, "warning: the architecture explanation was not written: %s\n", message(err))
		return
	}
	for _, c := range claims {
		k := archmap.Claim{Aspect: c.Aspect, Text: c.Text}
		for _, n := range c.Findings {
			k.Findings = append(k.Findings, ids[n-1])
		}
		s.claims = append(s.claims, k)
	}
}

// impactInput describes the map and its findings; ids are the findings' ids in
// request order.
func impactInput(m *archmap.Map, fs []finding.Finding, name func(finding.Finding) string) (in models.ImpactInput, ids []string) {
	kinds := map[string]string{archmap.TierUI: "user interface", archmap.TierEntry: "API", archmap.TierRoutes: "API routes", archmap.TierCode: "code",
		archmap.TierData: "dependency", archmap.TierDelivery: "build and release"}
	placed := append([]finding.Finding(nil), fs...)
	sort.SliceStable(placed, func(i, j int) bool {
		return finding.SeverityRank(finding.SeverityOf(placed[i])) < finding.SeverityRank(finding.SeverityOf(placed[j]))
	})
	used := map[string]bool{}
	for _, f := range placed {
		n := m.Node(m.Place(f.Location.File, f.Location.StartLine))
		if n == nil || len(in.Findings) >= maxImpactFindings {
			continue
		}
		used[n.ID] = true
		ids = append(ids, f.ID)
		title := f.Title
		if title == "" {
			title = name(f)
		}
		in.Findings = append(in.Findings, models.ImpactFinding{ID: len(ids), Name: title, Risk: f.Risk, Severity: finding.SeverityOf(f),
			Component: n.Label, Indirect: n.Tier == archmap.TierDelivery})
	}
	// The components with findings and what they touch, not the whole map.
	near := map[string]bool{}
	for _, e := range m.Edges {
		if a, b := m.Node(e.From), m.Node(e.To); (used[e.From] || used[e.To]) && a != nil && b != nil && a.Tier != archmap.TierDelivery && len(in.Connections) < 60 {
			near[e.From], near[e.To] = true, true
			in.Connections = append(in.Connections, a.Label+" -> "+b.Label)
		}
	}
	for _, n := range m.Nodes {
		if used[n.ID] || near[n.ID] {
			in.Components = append(in.Components, n.Label+" ("+kinds[n.Tier]+")")
		}
	}
	return in, ids
}
