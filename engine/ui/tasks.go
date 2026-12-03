// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Background tasks: console actions that can take a while (Auto Fix
// planning, applying a plan) run on the engine, so the person can go to
// any page meanwhile. The window at the bottom right, which also shows
// branch scans, lists each task with its progress and, once finished, a
// link to what it made. Tasks live in memory: a restart forgets them.

import (
	"net/http"
	"sort"
	"sync"
	"time"
)

// taskKeep is how long a finished task stays listed.
const taskKeep = time.Hour

// task is one background action, as the progress window shows it.
type task struct {
	ID string `json:"id"`
	// Kind is "autofix" (making a plan) or "apply" (applying one).
	Kind string `json:"kind"`
	// Key identifies what the task works on, so a second click on the
	// same thing joins the running task instead of starting another.
	Key   string    `json:"-"`
	Label string    `json:"label"`
	Actor string    `json:"-"`
	At    time.Time `json:"at"`
	Step  string    `json:"step,omitempty"`
	Pct   int       `json:"pct"`
	Done  bool      `json:"done"`
	Error string    `json:"error,omitempty"`
	// Note sums up the result; Link and LinkText point at it.
	Note     string `json:"note,omitempty"`
	Link     string `json:"link,omitempty"`
	LinkText string `json:"link_text,omitempty"`
	// PR is a pull request the task opened, when it opened one.
	PR      string    `json:"pr,omitempty"`
	Updated time.Time `json:"-"`
}

type taskStore struct {
	mu sync.Mutex
	m  map[string]*task
}

// start registers a task, or returns the running one with the same key
// (started reports which).
func (ts *taskStore) start(kind, key, label, actor string) (t task, started bool) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.m == nil {
		ts.m = map[string]*task{}
	}
	for id, old := range ts.m {
		if old.Done && time.Since(old.Updated) > taskKeep {
			delete(ts.m, id)
		}
	}
	for _, old := range ts.m {
		if !old.Done && old.Kind == kind && old.Key == key {
			return *old, false
		}
	}
	now := time.Now()
	nt := &task{ID: newPlanID(), Kind: kind, Key: key, Label: label, Actor: actor, At: now, Updated: now, Step: "Starting"}
	ts.m[nt.ID] = nt
	return *nt, true
}

// update changes a task under the lock.
func (ts *taskStore) update(id string, f func(*task)) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if t := ts.m[id]; t != nil {
		f(t)
		t.Updated = time.Now()
	}
}

// progress records a step and how far the task has got.
func (ts *taskStore) progress(id, step string, pct int) {
	ts.update(id, func(t *task) {
		if pct > t.Pct && pct < 100 {
			t.Pct = pct
		}
		t.Step = step
	})
}

// list is the tasks of one person, newest first.
func (ts *taskStore) list(actor string) []task {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	out := []task{}
	for _, t := range ts.m {
		if t.Actor != actor || (t.Done && time.Since(t.Updated) > taskKeep) {
			continue
		}
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

func (ts *taskStore) get(id string) (task, bool) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if t := ts.m[id]; t != nil {
		return *t, true
	}
	return task{}, false
}

// apiTasks lists the viewer's background tasks for the progress window.
func (s *server) apiTasks(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"tasks": s.tasks.list(s.actor(r))})
}

// inBackground is true when the console asked for the action to run as a
// background task (its JavaScript does; a plain form post waits instead).
func inBackground(r *http.Request) bool { return r.FormValue("background") == "1" }

// plural is "s" unless n is 1.
func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
