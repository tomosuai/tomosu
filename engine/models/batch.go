// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package models

// Batching: many functions go to the model in one request. A request may
// carry at most a budget of estimated tokens; when the next function would
// not fit, a new request is started. The estimate is deliberately on the high
// side, so batches stay under a model's real limit without a tokenizer (which
// differs per provider and would be a dependency).

// EstimateTokens estimates how many tokens s takes: about one per three
// characters. Source code averages three to four characters per token, so
// this rounds up.
func EstimateTokens(s string) int { return (len(s) + 2) / 3 }

// Pack splits items into batches in order. A batch holds items while
// overhead (the fixed instructions every request carries) plus the sum of the
// items' costs stays within budget; the next item that would not fit starts a
// new batch. An item that cannot fit in a request even alone is returned in
// tooBig, in order, and is in no batch. Each returned batch is non-empty.
func Pack[T any](items []T, cost func(T) int, overhead, budget int) (batches [][]T, tooBig []T) {
	var cur []T
	used := overhead
	for _, it := range items {
		c := cost(it)
		if overhead+c > budget {
			tooBig = append(tooBig, it)
			continue
		}
		if len(cur) > 0 && used+c > budget {
			batches = append(batches, cur)
			cur, used = nil, overhead
		}
		cur = append(cur, it)
		used += c
	}
	if len(cur) > 0 {
		batches = append(batches, cur)
	}
	return batches, tooBig
}

// Output sizes a reply may need, used to ask a provider that wants an
// explicit limit (Anthropic) for enough room.
const (
	minOutputTokens = 4096
	maxOutputTokens = 8192
)

// outputBudget turns an estimate of the reply size into a request limit,
// kept between a floor that covers small requests and a ceiling that models
// with a smaller maximum still accept.
func outputBudget(estimate int) int {
	switch {
	case estimate < minOutputTokens:
		return minOutputTokens
	case estimate > maxOutputTokens:
		return maxOutputTokens
	}
	return estimate
}
