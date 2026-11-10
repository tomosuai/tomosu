package rules

import (
	"path/filepath"
	"runtime"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, f, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(f), "..", "..")
}

// The v1 catalogue must always load and validate cleanly.
func TestCatalogueLoadsAndValidates(t *testing.T) {
	set, err := LoadPaths(filepath.Join(repoRoot(t), "rules", "v1"))
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := NewEvaluator(DefaultLimits)
	ps := Validate(set, ev)
	for _, p := range ps {
		if p.Error {
			t.Error(p)
		}
	}
	st := Summarize(set)
	// 102 runtime signals + 151 pre-merge checks + 87 error-code rows x 2.
	if st.Total != 102+151+87*2 {
		t.Errorf("total = %d", st.Total)
	}
	if st.ByTier[TierUnassigned] != st.Total {
		t.Errorf("every catalogue check must be tier unassigned; got %v", st.ByTier)
	}
	if st.Scored != 0 {
		t.Errorf("no catalogue entry should be scored before it is implemented; got %d", st.Scored)
	}
}

func TestErrorCodeRowExpandsToPairedChecks(t *testing.T) {
	set, err := LoadPaths(filepath.Join(repoRoot(t), "rules", "v1", "error-codes.yaml"),
		filepath.Join(repoRoot(t), "rules", "v1", "runtime-signals.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	pm, ok := set.Checks["E01.http-429.pre-merge"]
	if !ok {
		t.Fatal("missing pre-merge half of E01.http-429")
	}
	if pm.Kind != KindPreMerge || pm.PairsWith[0] != "E01.http-429.runtime" {
		t.Fatalf("unexpected: %+v", pm)
	}
	if rt := set.Checks["E01.http-429.runtime"]; rt == nil || rt.Kind != KindRuntime {
		t.Fatal("missing runtime half")
	}
}
