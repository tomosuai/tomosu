// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

// Browser sessions survive an engine restart: they are kept in the engine's
// state database (readable by the engine's user only), so rebuilding or
// restarting the engine does not ask everyone to sign in or unlock again.
//
// A GitHub session belongs to the app it was signed in with. Disconnecting
// leaves it asleep; connecting the same app again wakes it, and connecting
// another app never does. A session unlocked with the start-up key is kept
// only while the start-up key is the same.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/tomosuai/tomosu/engine/forge"
	"github.com/tomosuai/tomosu/engine/ghapp"
)

// sessionsDoc is the document the sessions are kept in.
const sessionsDoc = "ui/sessions"

const (
	// sessionTTL is how long a session lasts without being used; using it
	// extends it, up to sessionMaxAge after it started.
	sessionTTL    = 7 * 24 * time.Hour
	sessionMaxAge = 30 * 24 * time.Hour
)

type savedSession struct {
	ID        string                `json:"id"`
	CSRF      string                `json:"csrf"`
	Key       bool                  `json:"key,omitempty"`
	KeyName   string                `json:"key_name,omitempty"`
	AccessKey string                `json:"access_key,omitempty"`
	KeyFP     string                `json:"key_fp,omitempty"`
	Person    string                `json:"person,omitempty"`
	AppID     int64                 `json:"app_id,omitempty"`
	Resume    string                `json:"resume,omitempty"`
	Host      string                `json:"host,omitempty"`
	FTok      *forge.Token          `json:"forge_token,omitempty"`
	User      ghapp.User            `json:"user"`
	Token     ghapp.Token           `json:"token"`
	Repos     map[string]ghapp.Repo `json:"repos,omitempty"`
	ReposAt   time.Time             `json:"repos_at"`
	Started   time.Time             `json:"started"`
	Expires   time.Time             `json:"expires"`
}

// keyPrint identifies the start-up key without keeping it.
func keyPrint(token string) string {
	h := sha256.Sum256([]byte("session:" + token))
	return hex.EncodeToString(h[:8])
}

// load reads the kept sessions, dropping expired ones and key sessions made
// with another start-up key.
func (ss *sessions) load(token string) {
	if ss.db == nil {
		return
	}
	b, ok, err := ss.db.GetDoc(sessionsDoc)
	if err != nil || !ok {
		return
	}
	var saved []savedSession
	if json.Unmarshal(b, &saved) != nil {
		return
	}
	fp := keyPrint(token)
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for _, v := range saved {
		if time.Now().After(v.Expires) || (v.Key && v.AccessKey == "" && v.KeyFP != fp) {
			continue
		}
		se := &session{id: v.ID, csrf: v.CSRF, key: v.Key, keyName: v.KeyName, accessKey: v.AccessKey, keyFP: v.KeyFP,
			person: v.Person, appID: v.AppID, resume: v.Resume, host: v.Host, user: v.User, token: v.Token, repos: v.Repos, reposAt: v.ReposAt, started: v.Started, expires: v.Expires}
		if v.FTok != nil {
			se.ftok = *v.FTok
		}
		ss.m[v.ID] = se
	}
}

// saveLocked writes the sessions; ss.mu is held.
func (ss *sessions) saveLocked() {
	if ss.db == nil {
		return
	}
	out := make([]savedSession, 0, len(ss.m))
	for _, se := range ss.m {
		se.mu.Lock()
		v := savedSession{ID: se.id, CSRF: se.csrf, Key: se.key, KeyName: se.keyName, AccessKey: se.accessKey, KeyFP: se.keyFP,
			Person: se.person, AppID: se.appID, Resume: se.resume, Host: se.host, User: se.user, Token: se.token, Repos: se.repos, ReposAt: se.reposAt, Started: se.started, Expires: se.expires}
		if se.host != "" {
			t := se.ftok
			v.FTok = &t
		}
		out = append(out, v)
		se.mu.Unlock()
	}
	b, err := json.Marshal(out)
	if err != nil {
		return
	}
	_ = ss.db.PutDoc(sessionsDoc, b)
}

// save writes the sessions after one of them changed.
func (ss *sessions) save() {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	ss.saveLocked()
}
