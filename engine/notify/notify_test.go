// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package notify

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/smtp"
	"strings"
	"testing"
)

func TestSlackAndEmail(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
	}))
	defer srv.Close()
	n := New(Config{SlackWebhook: srv.URL, EmailTo: []string{"oncall@example.com"}, EmailFrom: "t@example.com", SMTPURL: "smtp://u:p@mail.example.com"})
	var addr, mail string
	n.send = func(a string, _ smtp.Auth, from string, to []string, msg []byte) error {
		addr, mail = a, string(msg)
		return nil
	}
	m := Message{Title: "A fix made production worse", Text: "error rate +40%", Link: "http://127.0.0.1:7600/recs/f-1"}
	if err := n.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "A fix made production worse") || !strings.Contains(got, "recs/f-1") {
		t.Errorf("slack body %s", got)
	}
	if addr != "mail.example.com:587" || !strings.Contains(mail, "Subject: A fix made production worse") || !strings.Contains(mail, "To: oncall@example.com") {
		t.Errorf("email %s %s", addr, mail)
	}
	if (Config{}).On() || !(Config{SlackWebhook: "x"}).On() || (Config{EmailTo: []string{"a"}}).On() {
		t.Error("On")
	}
}
