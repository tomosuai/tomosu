package fixes

import (
	"errors"
	"strings"
	"testing"
)

func TestApplyPatchRoundTripsAndFollowsMovedCode(t *testing.T) {
	a := "import x\n\ndef f():\n    r = get(u)\n    return r\n"
	b := "import x\n\ndef f():\n    r = get(u, timeout=10)\n    return r\n"
	p := LineDiff("app.py", []byte(a), []byte(b))
	got, err := ApplyPatch([]byte(a), p)
	if err != nil || string(got) != b {
		t.Fatalf("round trip: %v\n%q", err, got)
	}
	// Lines added above since the scan: the hunk is found further down.
	moved := "# header\n# more\n" + a
	got, err = ApplyPatch([]byte(moved), p)
	if err != nil || string(got) != "# header\n# more\n"+b {
		t.Fatalf("moved code: %v\n%q", err, got)
	}
	// The changed line itself is different now: refused, not half-applied.
	if _, err := ApplyPatch([]byte(strings.Replace(a, "get(u)", "fetch(u)", 1)), p); !errors.Is(err, ErrPatchStale) {
		t.Fatalf("a stale patch must be refused: %v", err)
	}
}
