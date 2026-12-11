// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package notify tells a person when one is needed (fix safety: a fix made
// production worse). Slack and email only. A message
// says what happened and where to look; it never carries code, logs or
// secrets.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/safehttp"
)

// Config is where alerts go. Empty fields turn that channel off.
type Config struct {
	SlackWebhook string
	EmailTo      []string
	EmailFrom    string
	SMTPURL      string // smtp://user:password@host:587
}

// On reports whether any channel is set up.
func (c Config) On() bool {
	return c.SlackWebhook != "" || (len(c.EmailTo) > 0 && c.SMTPURL != "")
}

// Message is one alert.
type Message struct {
	Title string
	Text  string
	Link  string // where to look, in the console
}

// Notifier sends alerts.
type Notifier struct {
	cfg  Config
	http *http.Client
	// send is replaceable in tests.
	send func(addr string, a smtp.Auth, from string, to []string, msg []byte) error
}

// New returns a notifier for cfg.
func New(cfg Config) *Notifier {
	return &Notifier{cfg: cfg, http: safehttp.Guard(&http.Client{Timeout: 10 * time.Second}), send: smtp.SendMail}
}

// Send sends m to every channel set up. It returns the channels' errors
// joined; one failing channel does not stop the other.
func (n *Notifier) Send(ctx context.Context, m Message) error {
	if n == nil {
		return nil
	}
	var errs []error
	if n.cfg.SlackWebhook != "" {
		errs = append(errs, n.slack(ctx, m))
	}
	if len(n.cfg.EmailTo) > 0 && n.cfg.SMTPURL != "" {
		errs = append(errs, n.email(m))
	}
	return errors.Join(errs...)
}

func (n *Notifier) slack(ctx context.Context, m Message) error {
	text := "*" + m.Title + "*\n" + m.Text
	if m.Link != "" {
		text += "\n<" + m.Link + "|Open in the console>"
	}
	body, _ := json.Marshal(map[string]string{"text": text})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.cfg.SlackWebhook, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("slack: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.http.Do(req)
	if err != nil {
		return fmt.Errorf("slack: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("slack: the webhook answered %s", resp.Status)
	}
	return nil
}

func (n *Notifier) email(m Message) error {
	u, err := url.Parse(n.cfg.SMTPURL)
	if err != nil || (u.Scheme != "smtp" && u.Scheme != "smtps") || u.Host == "" {
		return errors.New("email: notify.smtp_url must look like smtp://user:password@host:587")
	}
	host := u.Host
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(host, "587")
	}
	var auth smtp.Auth
	if u.User != nil {
		pw, _ := u.User.Password()
		h, _, _ := net.SplitHostPort(host)
		auth = smtp.PlainAuth("", u.User.Username(), pw, h)
	}
	from := n.cfg.EmailFrom
	if from == "" && u.User != nil {
		from = u.User.Username()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n", from, strings.Join(n.cfg.EmailTo, ", "), oneLine(m.Title), m.Text)
	if m.Link != "" {
		fmt.Fprintf(&b, "\r\nOpen in the console: %s\r\n", m.Link)
	}
	if err := n.send(host, auth, from, n.cfg.EmailTo, []byte(b.String())); err != nil {
		return fmt.Errorf("email: %w", err)
	}
	return nil
}

func oneLine(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }
