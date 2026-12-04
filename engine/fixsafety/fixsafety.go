// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package fixsafety is the engine side of fix safety's paid steps: it tells Tomosu cloud what
// happened to each accepted fix and how its service behaved before and after
// the fix was deployed, reads back the cloud's verdicts, and keeps them so
// the console and the confidence score can use them and the engine can act
// on them (alert, reopen, prepare or open a revert).
//
// The verdict is the cloud's; the
// engine never decides "regressed" itself. Everything sent is codes, stages,
// times and numbers: never code, diffs, file, function, service or
// repository names, pull request text or logs. Free installs and
// installs without the paid plan send nothing and behave exactly as before.
package fixsafety

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/tomosuai/tomosu/engine/outcome"
	"github.com/tomosuai/tomosu/engine/state"
)

// Event kinds, as sent to Tomosu cloud (the values are part of the cloud API).
const (
	KindOpened   = "opened"
	KindMerged   = "merged"
	KindClosed   = "closed"
	KindPresent  = "present"
	KindReverted = "reverted"
	KindDeployed = "deployed"
	KindWindow   = "window"
)

// Verdicts and actions, as the cloud answers them.
const (
	VerdictImproved     = "improved"
	VerdictNoChange     = "no_change"
	VerdictRegressed    = "regressed"
	VerdictInsufficient = "insufficient_traffic"

	ActionAlert         = "alert"
	ActionReopen        = "reopen"
	ActionPrepareRevert = "prepare_revert"
	ActionAutoRevert    = "auto_revert"
)

// Event is one thing that happened to a fix, by code.
type Event struct {
	EventID     string            `json:"event_id"`
	Fix         string            `json:"fix"`
	Rule        string            `json:"rule,omitempty"`
	RuleVersion int               `json:"rule_version,omitempty"`
	FixSource   string            `json:"fix_source,omitempty"`
	Context     map[string]string `json:"context,omitempty"`
	Host        string            `json:"host,omitempty"`
	Kind        string            `json:"kind"`
	At          time.Time         `json:"at"`
	Deploy      *Deploy           `json:"deploy,omitempty"`
	Window      *Window           `json:"window,omitempty"`
}

// Deploy says where a fix went live, by code.
type Deploy struct {
	Service string `json:"service"`
}

// Window is a service's numbers before a fix's deploy and since.
type Window struct {
	Service     string `json:"service"`
	Signal      string `json:"signal,omitempty"`
	StepSeconds int    `json:"step_seconds"`
	Before      Series `json:"before"`
	After       Series `json:"after"`
}

// Series is per-minute numbers from From.
type Series struct {
	From   time.Time            `json:"from"`
	Series map[string][]float64 `json:"series"`
}

// Payload is the body of POST /api/v1/outcomes.
type Payload struct {
	Install      string  `json:"install"`
	RulesVersion string  `json:"rules_version,omitempty"`
	Events       []Event `json:"events"`
}

// Verdict is the cloud's judgement of one fix.
type Verdict struct {
	Fix        string            `json:"fix"`
	At         time.Time         `json:"at"`
	Verdict    string            `json:"verdict"`
	Confidence float64           `json:"confidence,omitempty"`
	Summary    map[string]string `json:"summary,omitempty"`
	Actions    []string          `json:"actions,omitempty"`
}

// Has reports whether the verdict asks for action a.
func (v Verdict) Has(a string) bool {
	for _, x := range v.Actions {
		if x == a {
			return true
		}
	}
	return false
}

// Verdicts is the body of GET /api/v1/verdicts.
type Verdicts struct {
	Cursor   string    `json:"cursor"`
	Verdicts []Verdict `json:"verdicts"`
}

// Windows reads a service's numbers; nil when it has none.
type Windows func(service string, from, to time.Time) (requests, errorRate, avgMs []float64, start time.Time, ok bool)

// Before is how long before a deploy the service is compared with; After is
// the longest stretch since the deploy sent at once. Production is watched
// for as long as the fix is live: a new window goes every WindowEvery.
const (
	Before      = 2 * time.Hour
	After       = 2 * time.Hour
	WindowEvery = time.Hour
	// Watch is how long after its deploy a fix keeps being watched.
	Watch = 30 * 24 * time.Hour
)

// Coder turns names into the opaque codes the cloud sees (a keyed hash with
// this install's secret salt); only this engine can map them back.
type Coder struct{ Salt []byte }

// Code is the code for a name of a kind ("fix", "service").
func (c Coder) Code(kind, name string) string {
	m := hmac.New(sha256.New, c.Salt)
	m.Write([]byte(kind + "\x00" + name))
	return kind[:1] + "_" + hex.EncodeToString(m.Sum(nil))[:16]
}

// Build turns the fix timelines into events, by code. windows may be nil.
// Rule, rule version and fix source come from rule (by finding id).
func Build(ts []outcome.Timeline, c Coder, windows Windows, rule func(findingID string) (id string, version int, source, language string), now time.Time) []Event {
	var out []Event
	for _, t := range ts {
		fix := c.Code("fix", t.FindingID)
		base := Event{Fix: fix, Host: firstNonEmpty(t.Host, "github")}
		if rule != nil {
			id, v, src, lang := rule(t.FindingID)
			base.Rule, base.RuleVersion, base.FixSource = id, v, src
			if lang != "" {
				base.Context = map[string]string{"language": lang}
			}
		}
		if base.Rule == "" {
			base.Rule = t.CheckID
		}
		add := func(kind string, at *time.Time, mod func(*Event)) {
			if at == nil || at.IsZero() {
				return
			}
			e := base
			e.Kind, e.At = kind, at.UTC().Truncate(time.Second)
			if mod != nil {
				mod(&e)
			}
			e.EventID = eventID(e)
			out = append(out, e)
		}
		opened := t.OpenedAt
		add(KindOpened, &opened, nil)
		add(KindMerged, t.MergedAt, nil)
		add(KindClosed, t.ClosedAt, nil)
		add(KindPresent, t.PresentAt, nil)
		add(KindReverted, t.RevertedAt, nil)
		if t.DeployedAt == nil || t.RevertedAt != nil {
			continue
		}
		for _, svc := range t.Services {
			code := c.Code("service", svc)
			add(KindDeployed, t.DeployedAt, func(e *Event) { e.Deploy = &Deploy{Service: code} })
			if windows == nil || now.Sub(*t.DeployedAt) > Watch {
				continue
			}
			dep := t.DeployedAt.UTC()
			// One window per hour since the deploy: the latest hour's
			// numbers, so a regression days later is still seen.
			end := now.UTC().Truncate(WindowEvery)
			if end.Before(dep.Add(10 * time.Minute)) {
				continue
			}
			afterFrom := dep
			if end.Sub(afterFrom) > After {
				afterFrom = end.Add(-After)
			}
			breq, berr, bms, bstart, ok1 := windows(svc, dep.Add(-Before), dep)
			areq, aerr, ams, astart, ok2 := windows(svc, afterFrom, end)
			if !ok1 || !ok2 {
				continue
			}
			w := &Window{Service: code, StepSeconds: 60,
				Before: Series{From: bstart, Series: map[string][]float64{"requests": breq, "error_rate": berr, "avg_ms": bms}},
				After:  Series{From: astart, Series: map[string][]float64{"requests": areq, "error_rate": aerr, "avg_ms": ams}}}
			at := end
			add(KindWindow, &at, func(e *Event) { e.Window = w })
		}
	}
	return out
}

// eventID is stable for the same fact, so a resend is a duplicate.
func eventID(e Event) string {
	h := sha256.New()
	svc := ""
	if e.Deploy != nil {
		svc = e.Deploy.Service
	}
	if e.Window != nil {
		svc = e.Window.Service
	}
	h.Write([]byte(e.Fix + "\x00" + e.Kind + "\x00" + svc + "\x00" + e.At.Format(time.RFC3339)))
	return "e_" + hex.EncodeToString(h.Sum(nil))[:20]
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// Entitlement states.
const (
	EntitledUnknown = ""    // never asked
	EntitledYes     = "yes" // the cloud accepted outcomes
	EntitledNo      = "no"  // the cloud answered not entitled (402)
	EntitledOff     = "off" // the channel is turned off
)

// Store keeps what was sent, the verdicts and the cursor, in the engine's
// state database (document "fixsafety").
type Store struct {
	db *state.DB
	mu sync.Mutex
	st doc
}

type doc struct {
	Sent     map[string]time.Time `json:"sent"`
	Cursor   string               `json:"cursor,omitempty"`
	Verdicts map[string]Verdict   `json:"verdicts"` // by fix code
	Entitled string               `json:"entitled,omitempty"`
	Acted    map[string]string    `json:"acted,omitempty"` // fix code + action -> verdict time acted on
	LastSync time.Time            `json:"last_sync,omitempty"`
	LastErr  string               `json:"last_error,omitempty"`
}

const docName = "fixsafety"

// OpenStore opens the store in dataDir; without a state database it keeps
// everything in memory.
func OpenStore(dataDir string) *Store {
	s := &Store{st: doc{Sent: map[string]time.Time{}, Verdicts: map[string]Verdict{}, Acted: map[string]string{}}}
	if db, err := state.Open(dataDir); err == nil {
		s.db = db
		if b, ok, _ := db.GetDoc(docName); ok {
			_ = json.Unmarshal(b, &s.st)
		}
	}
	if s.st.Sent == nil {
		s.st.Sent = map[string]time.Time{}
	}
	if s.st.Verdicts == nil {
		s.st.Verdicts = map[string]Verdict{}
	}
	if s.st.Acted == nil {
		s.st.Acted = map[string]string{}
	}
	return s
}

func (s *Store) save() {
	if s.db == nil {
		return
	}
	b, _ := json.Marshal(s.st)
	_ = s.db.PutDoc(docName, b)
}

// Unsent returns the events not sent yet, oldest first.
func (s *Store) Unsent(es []Event) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Event
	for _, e := range es {
		if _, ok := s.st.Sent[e.EventID]; !ok {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// MarkSent records events as sent. Ids older than 60 days are forgotten.
func (s *Store) MarkSent(es []Event, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range es {
		s.st.Sent[e.EventID] = now
	}
	for id, at := range s.st.Sent {
		if now.Sub(at) > 60*24*time.Hour {
			delete(s.st.Sent, id)
		}
	}
	s.save()
}

// SetEntitled records what the cloud said about the paid plan.
func (s *Store) SetEntitled(v string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.Entitled != v {
		s.st.Entitled = v
		s.save()
	}
}

// Entitled is the last known entitlement.
func (s *Store) Entitled() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.Entitled
}

// Cursor is where the next verdicts request starts.
func (s *Store) Cursor() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.Cursor
}

// AddVerdicts keeps the latest verdict per fix and the new cursor.
func (s *Store) AddVerdicts(v Verdicts) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range v.Verdicts {
		if old, ok := s.st.Verdicts[x.Fix]; ok && old.At.After(x.At) {
			continue
		}
		s.st.Verdicts[x.Fix] = x
	}
	if v.Cursor != "" {
		s.st.Cursor = v.Cursor
	}
	s.save()
}

// Verdict is the latest verdict for a fix code.
func (s *Store) Verdict(fix string) (Verdict, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.st.Verdicts[fix]
	return v, ok
}

// All is every verdict, by fix code.
func (s *Store) All() map[string]Verdict {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]Verdict, len(s.st.Verdicts))
	for k, v := range s.st.Verdicts {
		out[k] = v
	}
	return out
}

// Acted reports whether action a was already carried out for this verdict,
// and records that it now is when mark is true.
func (s *Store) Acted(v Verdict, a string, mark bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := v.Fix + "\x00" + a
	done := s.st.Acted[k] == v.At.Format(time.RFC3339Nano)
	if !done && mark {
		s.st.Acted[k] = v.At.Format(time.RFC3339Nano)
		s.save()
	}
	return done
}

// SetSync records the last sync and its error ("" when it worked).
func (s *Store) SetSync(at time.Time, err string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st.LastSync, s.st.LastErr = at, err
	s.save()
}

// Status is what Setup health and the console show.
type Status struct {
	Entitled string    `json:"entitled"`
	LastSync time.Time `json:"last_sync,omitempty"`
	LastErr  string    `json:"last_error,omitempty"`
	Verdicts int       `json:"verdicts"`
}

// Status describes the store.
func (s *Store) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Status{Entitled: s.st.Entitled, LastSync: s.st.LastSync, LastErr: s.st.LastErr, Verdicts: len(s.st.Verdicts)}
}

// cloudText makes text from the cloud's verdict safe to show and to send
// on to Slack or e-mail: no control characters, no markup or Slack mention
// syntax (<!channel>, <@U123>, <#C1|x>, @here), and at most n characters.
func cloudText(s string, n int) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '<' || r == '>' || r == '&' || r == '`' || r == '*' || r == '_' || r == '~':
			continue
		case r == '@':
			b.WriteRune('＠')
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			b.WriteRune(' ')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if rs := []rune(out); len(rs) > n {
		out = strings.TrimSpace(string(rs[:n])) + "…"
	}
	return out
}

// Words says a verdict in plain words, for the console and notifications.
// What the cloud sent is cleaned first (cloudText).
func Words(v Verdict) string {
	parts := []string{}
	for _, k := range []string{"signal_change", "error_rate_change", "p95_change", "avg_ms_change"} {
		if x := cloudText(v.Summary[k], 40); x != "" {
			parts = append(parts, strings.ReplaceAll(strings.TrimSuffix(k, "_change"), "_", " ")+" "+x)
		}
	}
	detail := ""
	if len(parts) > 0 {
		detail = " (" + strings.Join(parts, ", ") + ")"
	}
	switch v.Verdict {
	case VerdictImproved:
		return "Fixed in production: the service got better after the deploy" + detail
	case VerdictNoChange:
		return "No change in production after the deploy" + detail
	case VerdictRegressed:
		return "Regressed: the service got worse after this fix was deployed" + detail
	case VerdictInsufficient:
		return "Watching: not enough traffic yet for a verdict"
	case "checks_failed":
		return "The pull request's checks failed"
	}
	return cloudText(v.Verdict, 80)
}
