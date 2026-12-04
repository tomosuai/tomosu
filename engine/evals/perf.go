// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package evals

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/tomosuai/tomosu/engine/indexer"
)

// Performance is an eval too: the corpus layer times indexing and rule
// checking and watches peak heap, and fails when a change makes any of them
// more than PerfTolerance worse than the stored baseline.
//
// Wall-clock time depends on the machine, so times are stored as a ratio to
// a calibration workload measured in the same run (indexing a fixed,
// generated Python file). The ratio moves when the engine's own work changes,
// not when the machine does.

// PerfTolerance is how much worse than the baseline a measure may get.
const PerfTolerance = 0.15

// Perf is one corpus run's performance.
type Perf struct {
	KLOC          int     `json:"kloc"`
	IndexSeconds  float64 `json:"index_seconds"`
	EvalSeconds   float64 `json:"eval_seconds"`
	CalibrationMS float64 `json:"calibration_ms"`
	// IndexRatio and EvalRatio are seconds per thousand lines divided by the
	// calibration time: the machine-independent measures that are compared.
	IndexRatio float64 `json:"index_ratio"`
	EvalRatio  float64 `json:"eval_ratio"`
	// PeakHeapMB is the largest heap seen while one repository was indexed
	// and checked.
	PeakHeapMB float64 `json:"peak_heap_mb"`
}

func (p *Perf) finish(calibration time.Duration) {
	p.CalibrationMS = float64(calibration.Microseconds()) / 1000
	if p.KLOC == 0 || p.CalibrationMS == 0 {
		return
	}
	p.IndexRatio = round(p.IndexSeconds*1000/float64(p.KLOC)/p.CalibrationMS, 1e5)
	p.EvalRatio = round(p.EvalSeconds*1000/float64(p.KLOC)/p.CalibrationMS, 1e5)
	p.IndexSeconds, p.EvalSeconds = round(p.IndexSeconds, 1e3), round(p.EvalSeconds, 1e3)
}

func round(f, scale float64) float64 { return float64(int64(f*scale+0.5)) / scale }

// regressions compares p with the stored baseline.
func (p Perf) regressions(old Perf) []string {
	var out []string
	check := func(name string, was, now float64) {
		if was > 0 && now > was*(1+PerfTolerance) {
			out = append(out, fmt.Sprintf("%s %.4g → %.4g (+%.0f%%, limit +%.0f%%)", name, was, now, 100*(now/was-1), 100*PerfTolerance))
		}
	}
	check("indexing time per thousand lines (calibrated)", old.IndexRatio, p.IndexRatio)
	check("rule checking time per thousand lines (calibrated)", old.EvalRatio, p.EvalRatio)
	check("peak heap MB", old.PeakHeapMB, p.PeakHeapMB)
	return out
}

func readPerf(path string) (*Perf, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p Perf
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &p, nil
}

// calibrate times a fixed workload: indexing a generated Python file. The
// best of several runs is used, which is the least affected by noise.
func calibrate() (time.Duration, error) {
	src := calibrationSource()
	ix, err := indexer.New("python")
	if err != nil {
		return 0, err
	}
	defer ix.Close()
	best := time.Duration(0)
	for i := 0; i < 7; i++ {
		runtime.GC()
		t := time.Now()
		for j := 0; j < 3; j++ {
			if _, err := ix.Index("calibration.py", src); err != nil {
				return 0, err
			}
		}
		if d := time.Since(t); best == 0 || d < best {
			best = d
		}
	}
	return best, nil
}

// calibrationSource is about 3,000 lines of ordinary Python: functions with
// calls, loops, try blocks, string formatting and SQL. It is generated from a
// fixed seed, so every run indexes the same text.
func calibrationSource() []byte {
	r := rand.New(rand.NewSource(1))
	var b strings.Builder
	b.WriteString("import json\nimport logging\nimport requests\n\nlog = logging.getLogger(__name__)\n\n")
	for i := 0; i < 150; i++ {
		fmt.Fprintf(&b, "def handler_%d(session, items, user_id):\n", i)
		fmt.Fprintf(&b, "    total = %d\n", r.Intn(100))
		b.WriteString("    for item in items:\n")
		b.WriteString("        try:\n")
		fmt.Fprintf(&b, "            resp = requests.get(f\"https://api.example.invalid/v%d/{item}\", timeout=%d)\n", r.Intn(3), 1+r.Intn(9))
		b.WriteString("            data = json.loads(resp.text)\n")
		b.WriteString("            total += data.get(\"value\", 0)\n")
		b.WriteString("        except (ValueError, requests.RequestException) as exc:\n")
		b.WriteString("            log.warning(\"lookup failed for %s: %s\", item, exc)\n")
		b.WriteString("            continue\n")
		fmt.Fprintf(&b, "    rows = session.execute(\"SELECT id, name FROM table_%d WHERE user_id = %%s\", (user_id,))\n", i)
		b.WriteString("    names = [row.name for row in rows if row.id > total]\n")
		b.WriteString("    if not names:\n        return None\n")
		b.WriteString("    with open(\"/tmp/out.txt\", \"w\") as fh:\n        fh.write(\",\".join(names))\n")
		b.WriteString("    return {\"total\": total, \"names\": names}\n\n\n")
	}
	return []byte(b.String())
}

// heapWatch samples the heap until stopped and reports the largest value.
type heapWatch struct {
	stop chan struct{}
	done sync.WaitGroup
	peak uint64
}

func watchHeap() *heapWatch {
	h := &heapWatch{stop: make(chan struct{})}
	h.done.Add(1)
	go func() {
		defer h.done.Done()
		t := time.NewTicker(50 * time.Millisecond)
		defer t.Stop()
		var ms runtime.MemStats
		for {
			runtime.ReadMemStats(&ms)
			if ms.HeapAlloc > h.peak {
				h.peak = ms.HeapAlloc
			}
			select {
			case <-h.stop:
				return
			case <-t.C:
			}
		}
	}()
	return h
}

func (h *heapWatch) Stop() float64 {
	close(h.stop)
	h.done.Wait()
	return float64(h.peak) / (1 << 20)
}
