package ui

import "testing"

func TestStatusMatches(t *testing.T) {
	detects := RuleRow{Status: "shadow", Implemented: true}
	candidate := RuleRow{Status: "candidate"}
	trusted := RuleRow{Status: "trusted", Implemented: true}
	for _, c := range []struct {
		row    RuleRow
		status string
		want   bool
	}{
		{detects, "", true}, {candidate, "", true},
		{detects, "detecting", true}, {candidate, "detecting", false},
		{candidate, "all", true}, {candidate, "candidate", true},
		{trusted, "active", true}, {detects, "active", false}, {detects, "shadow", true},
	} {
		if got := statusMatches(c.row, c.status); got != c.want {
			t.Errorf("statusMatches(%s implemented=%v, %q) = %v, want %v", c.row.Status, c.row.Implemented, c.status, got, c.want)
		}
	}
}
