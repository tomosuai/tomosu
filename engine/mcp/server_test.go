// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

// client drives a server over pipes, as an assistant would.
type client struct {
	t   *testing.T
	in  *io.PipeWriter
	out *bufio.Scanner
}

func start(t *testing.T, s *Server) *client {
	t.Helper()
	cr, cw := io.Pipe() // client -> server
	sr, sw := io.Pipe() // server -> client
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = s.Serve(ctx, cr, sw); sw.Close(); close(done) }()
	t.Cleanup(func() { cw.Close(); cancel(); <-done })
	sc := bufio.NewScanner(sr)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	return &client{t: t, in: cw, out: sc}
}

func (c *client) send(v any) {
	b, _ := json.Marshal(v)
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) next() map[string]any {
	c.t.Helper()
	got := make(chan map[string]any, 1)
	go func() {
		if !c.out.Scan() {
			got <- nil
			return
		}
		var m map[string]any
		_ = json.Unmarshal(c.out.Bytes(), &m)
		got <- m
	}()
	select {
	case m := <-got:
		if m == nil {
			c.t.Fatal("server closed")
		}
		return m
	case <-time.After(5 * time.Second):
		c.t.Fatal("no answer from the server")
	}
	return nil
}

func (c *client) call(id int, method string, params any) map[string]any {
	c.t.Helper()
	c.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	return c.next()
}

func testServer() *Server {
	s := New("tomosu", "test", "Use the tools.")
	s.AddTool(&Tool{Name: "echo", Title: "Echo", Description: "says it back", ReadOnly: true,
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"text": map[string]any{"type": "string"},
			"mode": map[string]any{"type": "string", "enum": []string{"plain", "loud"}},
		}, "required": []string{"text"}},
		Handler: func(ctx context.Context, c *Call) (*Result, error) {
			s := c.Args["text"].(string)
			if c.Args["mode"] == "loud" {
				s = strings.ToUpper(s)
			}
			return &Result{Text: s, Structured: map[string]any{"text": s}}, nil
		}})
	s.AddTool(&Tool{Name: "apply", Description: "changes something", Destructive: true,
		Handler: func(ctx context.Context, c *Call) (*Result, error) {
			ok, asked, err := c.Confirm(ctx, "Apply it?")
			if err != nil {
				return nil, err
			}
			if !asked {
				return &Result{Text: "cannot ask"}, nil
			}
			if !ok {
				return &Result{Text: "declined"}, nil
			}
			return &Result{Text: "applied"}, nil
		}})
	s.AddPrompt(&Prompt{Name: "triage", Description: "Triage a repository",
		Arguments: []PromptArg{{Name: "repo", Required: true}},
		Text:      func(a map[string]string) string { return "Triage " + a["repo"] }})
	s.AddResource(&Resource{URI: "tomosu://docs/parity", Name: "parity", MIMEType: "text/markdown",
		Read: func(context.Context) (string, error) { return "# parity", nil }})
	return s
}

func result(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	r, ok := m["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", m)
	}
	return r
}

func text(t *testing.T, m map[string]any) string {
	t.Helper()
	c := result(t, m)["content"].([]any)
	return c[0].(map[string]any)["text"].(string)
}

func TestInitializeAndListTools(t *testing.T) {
	c := start(t, testServer())
	r := result(t, c.call(1, "initialize", map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}}))
	if r["protocolVersion"] != "2025-03-26" {
		t.Errorf("version = %v, want the client's", r["protocolVersion"])
	}
	if r["instructions"] != "Use the tools." {
		t.Errorf("instructions = %v", r["instructions"])
	}
	r = result(t, c.call(2, "initialize", map[string]any{"protocolVersion": "1999-01-01"}))
	if r["protocolVersion"] != Versions[0] {
		t.Errorf("unknown version answered %v, want %s", r["protocolVersion"], Versions[0])
	}
	tools := result(t, c.call(3, "tools/list", nil))["tools"].([]any)
	if len(tools) != 2 {
		t.Fatalf("tools = %d, want 2", len(tools))
	}
	first := tools[1].(map[string]any) // sorted: apply, echo
	ann := first["annotations"].(map[string]any)
	if first["name"] != "echo" || ann["readOnlyHint"] != true {
		t.Errorf("echo tool = %v", first)
	}
}

func TestCallTool(t *testing.T) {
	c := start(t, testServer())
	c.call(1, "initialize", map[string]any{})
	m := c.call(2, "tools/call", map[string]any{"name": "echo", "arguments": map[string]any{"text": "hi", "mode": "loud"}})
	if got := text(t, m); got != "HI" {
		t.Errorf("echo = %q", got)
	}
	if sc := result(t, m)["structuredContent"].(map[string]any); sc["text"] != "HI" {
		t.Errorf("structured = %v", sc)
	}
	for name, args := range map[string]map[string]any{
		"missing": {},
		"unknown": {"text": "a", "colour": "red"},
		"enum":    {"text": "a", "mode": "quiet"},
		"type":    {"text": 3},
	} {
		m := c.call(3, "tools/call", map[string]any{"name": "echo", "arguments": args})
		if result(t, m)["isError"] != true {
			t.Errorf("%s: bad arguments accepted: %v", name, m)
		}
	}
	if m := c.call(4, "tools/call", map[string]any{"name": "nope"}); m["error"] == nil {
		t.Errorf("unknown tool answered %v", m)
	}
	if m := c.call(5, "nope/nope", nil); m["error"].(map[string]any)["code"].(float64) != codeMethodNotFound {
		t.Errorf("unknown method answered %v", m)
	}
}

func TestConfirmAsksTheClient(t *testing.T) {
	for _, answer := range []string{"accept", "decline"} {
		c := start(t, testServer())
		c.call(1, "initialize", map[string]any{"capabilities": map[string]any{"elicitation": map[string]any{}}})
		c.send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": "apply"}})
		ask := c.next()
		if ask["method"] != "elicitation/create" {
			t.Fatalf("server sent %v, want an elicitation", ask)
		}
		c.send(map[string]any{"jsonrpc": "2.0", "id": ask["id"], "result": map[string]any{"action": answer, "content": map[string]any{"confirm": true}}})
		got := text(t, c.next())
		want := map[string]string{"accept": "applied", "decline": "declined"}[answer]
		if got != want {
			t.Errorf("%s: tool said %q, want %q", answer, got, want)
		}
	}
}

func TestConfirmWithoutElicitation(t *testing.T) {
	c := start(t, testServer())
	c.call(1, "initialize", map[string]any{})
	if got := text(t, c.call(2, "tools/call", map[string]any{"name": "apply"})); got != "cannot ask" {
		t.Errorf("tool said %q, want it told the client cannot ask", got)
	}
}

func TestPromptsAndResources(t *testing.T) {
	c := start(t, testServer())
	c.call(1, "initialize", map[string]any{})
	if ps := result(t, c.call(2, "prompts/list", nil))["prompts"].([]any); len(ps) != 1 {
		t.Errorf("prompts = %v", ps)
	}
	r := result(t, c.call(3, "prompts/get", map[string]any{"name": "triage", "arguments": map[string]any{"repo": "shop"}}))
	msg := r["messages"].([]any)[0].(map[string]any)["content"].(map[string]any)["text"]
	if msg != "Triage shop" {
		t.Errorf("prompt text = %v", msg)
	}
	if m := c.call(4, "prompts/get", map[string]any{"name": "triage"}); m["error"] == nil {
		t.Error("prompt without its required argument was accepted")
	}
	r = result(t, c.call(5, "resources/read", map[string]any{"uri": "tomosu://docs/parity"}))
	if r["contents"].([]any)[0].(map[string]any)["text"] != "# parity" {
		t.Errorf("resource = %v", r)
	}
}

func TestNotificationsGetNoAnswerAndBadJSONDoes(t *testing.T) {
	c := start(t, testServer())
	c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	if _, err := c.in.Write([]byte("{not json\n")); err != nil {
		t.Fatal(err)
	}
	m := c.next() // the parse error, not an answer to the notification
	if m["error"].(map[string]any)["code"].(float64) != codeParse {
		t.Errorf("got %v, want a parse error", m)
	}
}

func TestHandleOne(t *testing.T) {
	s := testServer()
	out := s.HandleOne(context.Background(), []byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"apply"}}`))
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	if got := text(t, m); got != "cannot ask" {
		t.Errorf("over HTTP the tool said %q, want it told the client cannot ask", got)
	}
	if out := s.HandleOne(context.Background(), []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); out != nil {
		t.Errorf("a notification got %s", out)
	}
}

// The server must end when the client goes away or the process is told to
// stop, or an engine is left running with nobody using it.
func TestServeEnds(t *testing.T) {
	serve := func(ctx context.Context, s *Server, r io.Reader) <-chan struct{} {
		done := make(chan struct{})
		go func() { _ = s.Serve(ctx, r, io.Discard); close(done) }()
		return done
	}
	ends := func(what string, done <-chan struct{}) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the server is still running", what)
		}
	}
	asking := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{"elicitation":{}}}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"apply","arguments":{}}}` + "\n"
	ends("client gone while asked to confirm", serve(context.Background(), testServer(), strings.NewReader(asking)))

	ctx, cancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	defer pw.Close()
	done := serve(ctx, testServer(), pr)
	cancel()
	ends("told to stop with input open", done)

	old := stopWait
	stopWait = 50 * time.Millisecond
	defer func() { stopWait = old }()
	s, started, release := testServer(), make(chan struct{}), make(chan struct{})
	defer close(release)
	s.AddTool(&Tool{Name: "stuck", Handler: func(context.Context, *Call) (*Result, error) { close(started); <-release; return nil, nil }})
	ctx, cancel = context.WithCancel(context.Background())
	pr2, pw2 := io.Pipe()
	defer pw2.Close()
	done = serve(ctx, s, pr2)
	_, _ = io.WriteString(pw2, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"stuck"}}`+"\n")
	<-started
	cancel()
	ends("told to stop during a call that does not", done)
}

// Input that simply ends (a script piping requests in) still gets answers.
func TestServeAnswersWhatWasAskedBeforeTheInputEnded(t *testing.T) {
	s := testServer()
	s.AddTool(&Tool{Name: "slow", Handler: func(context.Context, *Call) (*Result, error) {
		time.Sleep(100 * time.Millisecond)
		return &Result{Text: "finished"}, nil
	}})
	var out strings.Builder
	if err := s.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow"}}`+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "finished") {
		t.Errorf("answer = %q", out.String())
	}
}
