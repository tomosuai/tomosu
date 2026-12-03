// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package main

import (
	"fmt"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/models"
)

// loggedLineNear is how many lines from a logged line a cause the model named
// still counts as being about it.
const loggedLineNear = 2

// loggedLineCauses reports the line production says an error comes from when
// the model named nothing near it. A runtime investigation knows, from the
// logs and exceptions, which line of which function logs or raises the error
// (the clues); the model is asked about the function and may list weaker
// problems in it instead. The error's own line is never left out: for each
// function the agent read, the strongest logged or raised clue inside it that
// no named cause is near becomes a suggestion, to be grounded and drafted like
// the model's own. At most one per function.
func loggedLineCauses(items []reviewItem, clues []finding.Clue, named []models.BatchSuggestion, cats []models.Category) []models.BatchSuggestion {
	if len(cats) == 0 {
		return nil
	}
	category := cats[0].ID
	for _, c := range cats {
		if c.ID == "21" { // error-handling semantics: where an error is thrown or logged
			category = c.ID
			break
		}
	}
	var out []models.BatchSuggestion
	for _, it := range items {
		lines := strings.Split(strings.TrimRight(it.region.Text, "\n"), "\n")
		for _, c := range clues { // strongest first
			if c.Kind != finding.ClueLog && c.Kind != finding.ClueException {
				continue
			}
			rel := c.Line - it.region.StartLine + 1
			if c.File != it.t.file.Path || rel < 1 || rel > len(lines) || strings.TrimSpace(lines[rel-1]) == "" {
				continue
			}
			if nearNamed(named, it.fn.ID, rel) {
				break // the model already named a cause here; the next function
			}
			out = append(out, models.BatchSuggestion{Function: it.fn.ID, Suggestion: models.Suggestion{
				Category: category, Line: rel, EndLine: rel, Quote: strings.TrimSpace(lines[rel-1]),
				Title: "Production reports an error from this line",
				Risk: fmt.Sprintf("Production data points at this line: it %s. This was found from the production logs and exceptions, not by the model reading the code.",
					strings.TrimSpace(c.Detail)),
				Recommendation: "Find what runs before this line and makes the request fail or stall, and fix that cause: look for code that throws, loops for long, or blocks the event loop ahead of it. Fixing only the log line leaves the failure in place.",
				Severity:       "high",
			}})
			break
		}
	}
	return out
}

// nearNamed says whether a cause the model named in the function lies within
// loggedLineNear lines of the line.
func nearNamed(named []models.BatchSuggestion, fn, line int) bool {
	for _, g := range named {
		if g.Function != fn {
			continue
		}
		end := g.EndLine
		if end < g.Line {
			end = g.Line
		}
		if line >= g.Line-loggedLineNear && line <= end+loggedLineNear {
			return true
		}
	}
	return false
}
