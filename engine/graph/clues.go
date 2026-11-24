package graph

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/tomosuai/tomosu/engine/finding"
)

// Clues gathers the places in code that production data points at for one
// subject: where a runtime signal's investigation starts (CLAUDE.md §6.3a).
// A clue is a code location from the links table with a weight: the link's
// confidence times the share of the problem it accounts for. The sources are
// the subject's own link, exceptions raised on the operations involved (by
// stack frame) and outbound calls made while serving them. For a service- or
// metric-wide subject the operations are the service's worst endpoints, and
// its most frequent warning and error log statements count too.
func (s *Store) Clues(subj Subject, w Window) ([]finding.Clue, error) {
	_, from, _, _ := w.minutes()
	svc := subj.Service.ID
	var out []finding.Clue
	add := func(kind, linkSubject string, weight float64, detail string) error {
		l, err := s.LinkFor(svc, linkSubject)
		if err != nil || l == nil || l.File == "" {
			return err
		}
		out = append(out, finding.Clue{Kind: kind, Repo: l.Repo, Commit: l.Commit, File: l.File, Line: l.Line, Symbol: l.Symbol,
			Weight: round2(math.Min(1, weight) * l.Confidence), Detail: detail})
		return nil
	}
	if err := add(finding.ClueLinked, subj.LinkSubject, 1, "where "+subj.Label+" is handled"); err != nil {
		return nil, err
	}
	ops, worst, err := s.clueOps(subj, from)
	if err != nil {
		return nil, err
	}
	for _, op := range worst {
		if err := add(finding.ClueLinked, fmt.Sprintf("op:%d", op.id), 0.6, "one of the service's worst endpoints: "+op.name); err != nil {
			return nil, err
		}
	}
	for _, op := range ops {
		if err := s.exceptionClues(svc, op, from, add); err != nil {
			return nil, err
		}
		if err := s.callClues(op, from, add); err != nil {
			return nil, err
		}
	}
	// Log statements cannot be tied to one operation without trace ids, so
	// the service's error logs are clues only for service- and metric-wide
	// signals (a log signal has its own link).
	if len(worst) > 0 {
		if err := s.logClues(svc, from, add); err != nil {
			return nil, err
		}
	}
	return dedupeClues(out), nil
}

type clueOp struct {
	id   int64
	name string
}

// clueOps returns the operations a subject is about, and for service- and
// metric-wide subjects the service's worst endpoints (by errors, then time).
func (s *Store) clueOps(subj Subject, from int64) (ops []int64, worst []clueOp, err error) {
	var a, b int64
	switch {
	case strings.HasPrefix(subj.Key, "endpoint:"):
		fmt.Sscanf(subj.Key, "endpoint:%d", &a)
		return []int64{a}, nil, nil
	case strings.HasPrefix(subj.Key, "call:"):
		fmt.Sscanf(subj.Key, "call:%d:%d", &a, &b)
		if a != 0 {
			return []int64{a, b}, nil, nil
		}
		return []int64{b}, nil, nil
	case strings.HasPrefix(subj.Key, "service:"), strings.HasPrefix(subj.Key, "metric:"):
		rows, err := s.db.Query(`SELECT o.id, o.name FROM operations o JOIN op_minutes m ON m.op_id = o.id
			WHERE o.service_id = ? AND o.kind IN ('server', 'consumer') AND m.minute >= ?
			GROUP BY o.id ORDER BY sum(m.errors) DESC, sum(m.sum_ms) DESC LIMIT 3`, subj.Service.ID, from)
		if err != nil {
			return nil, nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var o clueOp
			if err := rows.Scan(&o.id, &o.name); err != nil {
				return nil, nil, err
			}
			ops, worst = append(ops, o.id), append(worst, o)
		}
		return ops, worst, rows.Err()
	}
	return nil, nil, nil
}

type addClue func(kind, linkSubject string, weight float64, detail string) error

func (s *Store) exceptionClues(svc, op, from int64, add addClue) error {
	rows, err := s.db.Query(`SELECT type, message, count FROM exceptions WHERE service_id = ? AND op_id = ? AND last_seen >= ?
		ORDER BY count DESC LIMIT 3`, svc, op, from*1000)
	if err != nil {
		return err
	}
	type exc struct {
		typ, msg string
		n        int64
	}
	var es []exc
	var total int64
	for rows.Next() {
		var e exc
		if err := rows.Scan(&e.typ, &e.msg, &e.n); err != nil {
			rows.Close()
			return err
		}
		es, total = append(es, e), total+e.n
	}
	rows.Close()
	for _, e := range es {
		d := fmt.Sprintf("raised %s (%d times)", e.typ, e.n)
		if m := strings.TrimSpace(e.msg); m != "" {
			d = fmt.Sprintf("raised %s: %s (%d times)", e.typ, clip(m, 120), e.n)
		}
		if err := add(finding.ClueException, fmt.Sprintf("exc:%d:%s", op, e.typ), 0.5+0.5*ratio(float64(e.n), float64(total)), d); err != nil {
			return err
		}
	}
	return nil
}

// callClues points at the code making the outbound calls that account for
// most of an operation's failed calls or time spent waiting on calls.
func (s *Store) callClues(op, from int64, add addClue) error {
	// A callee operation reached from several callers ("INSERT → postgresql"
	// from two endpoints) has one stored link, from whichever caller linked it
	// best, so it cannot say where this caller's calls are made: point at the
	// caller instead, whose code the investigation follows down its callees.
	rows, err := s.db.Query(`SELECT e.callee_op, d.name, d.peer, sum(e.calls), sum(e.errors), sum(e.sum_ms),
		(SELECT count(DISTINCT x.caller_op) FROM edge_minutes x WHERE x.callee_op = e.callee_op AND x.minute >= ?) FROM edge_minutes e
		JOIN operations d ON d.id = e.callee_op WHERE e.caller_op = ? AND e.minute >= ? GROUP BY e.callee_op`, from, op, from)
	if err != nil {
		return err
	}
	type call struct {
		op                int64
		name              string
		calls, errs       int64
		ms                float64
		errShare, msShare float64
		shared            bool
	}
	var cs []call
	var errs int64
	var ms float64
	for rows.Next() {
		var c call
		var peer string
		var callers int64
		if err := rows.Scan(&c.op, &c.name, &peer, &c.calls, &c.errs, &c.ms, &callers); err != nil {
			rows.Close()
			return err
		}
		if peer != "" {
			c.name += " → " + peer
		}
		c.shared = callers > 1
		cs, errs, ms = append(cs, c), errs+c.errs, ms+c.ms
	}
	rows.Close()
	for i := range cs {
		cs[i].errShare, cs[i].msShare = ratio(float64(cs[i].errs), float64(errs)), ratio(cs[i].ms, ms)
	}
	share := func(c call) float64 { return math.Max(c.errShare, c.msShare) }
	sort.Slice(cs, func(i, j int) bool { return share(cs[i]) > share(cs[j]) })
	for i, c := range cs {
		if i == 3 || share(c) < 0.1 {
			break
		}
		d := fmt.Sprintf("calls %s: %.0f%% of the time spent waiting on calls", c.name, c.msShare*100)
		if c.errs > 0 {
			d = fmt.Sprintf("calls %s: %d of %d calls failed (%.0f%% of failed calls)", c.name, c.errs, c.calls, c.errShare*100)
		}
		target := c.op
		if c.shared {
			target = op
		}
		if err := add(finding.ClueCall, fmt.Sprintf("op:%d", target), 0.3+0.6*share(c), d); err != nil {
			return err
		}
	}
	return nil
}

// logClues points at the service's most frequent warning and error log
// statements (severity 13 and above) that are linked to code.
func (s *Store) logClues(svc, from int64, add addClue) error {
	rows, err := s.db.Query(`SELECT t.id, t.template, t.severity, sum(m.count) FROM log_templates t JOIN log_minutes m ON m.template_id = t.id
		WHERE t.service_id = ? AND t.severity >= 13 AND m.minute >= ? GROUP BY t.id ORDER BY 4 DESC LIMIT 3`, svc, from)
	if err != nil {
		return err
	}
	type tpl struct {
		id   int64
		text string
		sev  int
		n    int64
	}
	var ts []tpl
	var total int64
	for rows.Next() {
		var t tpl
		if err := rows.Scan(&t.id, &t.text, &t.sev, &t.n); err != nil {
			rows.Close()
			return err
		}
		ts, total = append(ts, t), total+t.n
	}
	rows.Close()
	for _, t := range ts {
		level, w := "warning", 0.3
		if t.sev >= 17 {
			level, w = "error", 0.4
		}
		d := fmt.Sprintf("logged %s %q (%d times)", level, clip(t.text, 100), t.n)
		if err := add(finding.ClueLog, fmt.Sprintf("log:%d", t.id), w+0.4*ratio(float64(t.n), float64(total)), d); err != nil {
			return err
		}
	}
	return nil
}

// dedupeClues keeps the strongest clue per kind and code location, strongest
// first.
func dedupeClues(in []finding.Clue) []finding.Clue {
	type key struct {
		kind, file string
		line       int
	}
	best := map[key]int{}
	var out []finding.Clue
	for _, c := range in {
		k := key{c.Kind, c.File, c.Line}
		if i, ok := best[k]; ok {
			if c.Weight > out[i].Weight {
				out[i] = c
			}
			continue
		}
		best[k] = len(out)
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Weight > out[j].Weight })
	return out
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
