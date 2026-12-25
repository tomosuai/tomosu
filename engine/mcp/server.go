// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Package mcp is a small Model Context Protocol server: JSON-RPC 2.0 over
// newline-delimited messages (stdio) or single HTTP requests. It knows
// nothing about the engine; the engine registers tools, prompts and
// resources. It has no dependencies outside the standard library, so the
// engine still builds offline and in air-gapped installs.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Versions this server speaks, newest first. A client asking for one of
// them gets it; any other request gets the newest.
var Versions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
)

// Tool is one thing an assistant can do.
type Tool struct {
	Name        string
	Title       string
	Description string
	// InputSchema is a JSON Schema object for the arguments.
	InputSchema map[string]any
	// ReadOnly tools change nothing; Destructive ones change code, data or
	// settings (clients use these hints to ask the person first).
	ReadOnly, Destructive bool
	// Handler runs the tool. The returned text is shown to the assistant;
	// structured, when not nil, is sent as structuredContent too.
	Handler func(ctx context.Context, call *Call) (*Result, error)
}

// Result is what a tool answers.
type Result struct {
	Text       string
	Structured any
	IsError    bool
}

// Call is one tools/call: its arguments and a way back to the client.
type Call struct {
	Args    map[string]any
	session *Session
	token   any
}

// Prompt is a ready-made starting point (shown as a slash command).
type Prompt struct {
	Name        string
	Title       string
	Description string
	Arguments   []PromptArg
	// Text builds the user message from the arguments.
	Text func(args map[string]string) string
}

// PromptArg is one argument of a prompt.
type PromptArg struct {
	Name, Description string
	Required          bool
}

// Resource is something an assistant can read.
type Resource struct {
	URI, Name, Description, MIMEType string
	Read                             func(ctx context.Context) (string, error)
}

// Server holds what is registered. Register everything before serving.
type Server struct {
	Name, Version, Instructions string

	tools     map[string]*Tool
	prompts   map[string]*Prompt
	resources map[string]*Resource
}

// New returns an empty server.
func New(name, version, instructions string) *Server {
	return &Server{Name: name, Version: version, Instructions: instructions,
		tools: map[string]*Tool{}, prompts: map[string]*Prompt{}, resources: map[string]*Resource{}}
}

// AddTool registers a tool; a second tool with the same name panics, as a
// programming error.
func (s *Server) AddTool(t *Tool) {
	if _, dup := s.tools[t.Name]; dup {
		panic("mcp: tool registered twice: " + t.Name)
	}
	if t.InputSchema == nil {
		t.InputSchema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	s.tools[t.Name] = t
}

// AddPrompt registers a prompt.
func (s *Server) AddPrompt(p *Prompt) { s.prompts[p.Name] = p }

// AddResource registers a resource.
func (s *Server) AddResource(r *Resource) { s.resources[r.URI] = r }

// Tools lists the registered tools by name.
func (s *Server) Tools() []*Tool {
	out := make([]*Tool, 0, len(s.tools))
	for _, t := range s.tools {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// --- wire format ---

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

// Session is one connected client.
type Session struct {
	srv *Server

	mu      sync.Mutex // guards w
	w       io.Writer
	nextID  atomic.Int64
	pending sync.Map // id string -> chan message

	// caps are the client's capabilities from initialize.
	capMu sync.RWMutex
	caps  map[string]json.RawMessage

	// gone is closed when the client stops sending: nothing it was asked
	// will be answered any more.
	gone chan struct{}
}

func (s *Server) newSession(w io.Writer) *Session {
	return &Session{srv: s, w: w, gone: make(chan struct{})}
}

func (ss *Session) send(m message) error {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if _, err := ss.w.Write(append(b, '\n')); err != nil {
		return err
	}
	if f, ok := ss.w.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}

// ClientCan says whether the client declared a capability in initialize
// (for example "elicitation").
func (ss *Session) ClientCan(name string) bool {
	ss.capMu.RLock()
	defer ss.capMu.RUnlock()
	_, ok := ss.caps[name]
	return ok
}

// request sends a request to the client and waits for its answer.
func (ss *Session) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := fmt.Sprintf("s%d", ss.nextID.Add(1))
	ch := make(chan message, 1)
	ss.pending.Store(id, ch)
	defer ss.pending.Delete(id)
	p, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	rawID, _ := json.Marshal(id)
	if err := ss.send(message{ID: rawID, Method: method, Params: p}); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-ss.gone:
		return nil, errClientGone
	case m := <-ch:
		if m.Error != nil {
			return nil, m.Error
		}
		return m.Result, nil
	}
}

// Confirm asks the person, through the client, to confirm an action. It
// returns ok=false with asked=false when the client cannot ask (it did not
// declare elicitation).
func (c *Call) Confirm(ctx context.Context, question string) (ok, asked bool, err error) {
	if c.session == nil || !c.session.ClientCan("elicitation") {
		return false, false, nil
	}
	res, err := c.session.request(ctx, "elicitation/create", map[string]any{
		"message": question,
		"requestedSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"confirm": map[string]any{"type": "boolean", "title": "Go ahead", "description": question},
			},
			"required": []string{"confirm"},
		},
	})
	if err != nil {
		return false, true, err
	}
	var r struct {
		Action  string         `json:"action"`
		Content map[string]any `json:"content"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return false, true, err
	}
	yes, _ := r.Content["confirm"].(bool)
	return r.Action == "accept" && yes, true, nil
}

// Progress reports progress on a long call, when the client asked for it.
func (c *Call) Progress(done, total float64, note string) {
	if c.session == nil || c.token == nil {
		return
	}
	p := map[string]any{"progressToken": c.token, "progress": done, "message": note}
	if total > 0 {
		p["total"] = total
	}
	b, _ := json.Marshal(p)
	_ = c.session.send(message{Method: "notifications/progress", Params: b})
}

var errClientGone = errors.New("the client disconnected before answering")

// How long Serve waits for calls still running: after the client stops
// sending (their answers may still be read), and after ctx is done.
var (
	drainWait = 2 * time.Minute
	stopWait  = 5 * time.Second
)

// Serve reads newline-delimited JSON-RPC messages from r and answers on w
// until r ends or ctx is done. Requests are handled concurrently, so a tool
// can wait on the client (elicitation) while other messages flow. It returns
// soon after either, even while r is blocked or a call does not stop.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ss := s.newSession(w)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16<<20)
	var wg sync.WaitGroup
	wait := func(limit time.Duration, stop <-chan struct{}) {
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-stop:
		case <-time.After(limit):
		}
	}
	// Reading r can block for ever, so it has its own goroutine.
	lines := make(chan string)
	var readErr error
	go func() {
		defer close(lines)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
		readErr = sc.Err()
	}()
	for {
		var line string
		select {
		case <-ctx.Done():
			wait(stopWait, nil)
			return nil
		case l, ok := <-lines:
			if !ok {
				if ctx.Err() != nil {
					wait(stopWait, nil)
					return nil
				}
				close(ss.gone)
				wait(drainWait, ctx.Done())
				return readErr
			}
			line = strings.TrimSpace(l)
		}
		if line == "" {
			continue
		}
		var m message
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			_ = ss.send(message{ID: json.RawMessage("null"), Error: &rpcError{codeParse, "parse error: " + err.Error()}})
			continue
		}
		if m.Method == "" { // an answer to one of our requests
			if ch, ok := ss.pending.Load(idKey(m.ID)); ok {
				select {
				case ch.(chan message) <- m:
				default: // answered twice
				}
			}
			continue
		}
		if m.Method == "initialize" { // handled in order: capabilities must be set before anything else runs
			ss.answer(ctx, m)
			continue
		}
		wg.Add(1)
		go func(m message) { defer wg.Done(); ss.answer(ctx, m) }(m)
	}
}

// HandleOne answers a single message (HTTP transport). It returns nil for
// notifications. Server-to-client requests are not possible on this path,
// so tools that need confirmation are told the client cannot ask.
func (s *Server) HandleOne(ctx context.Context, body []byte) []byte {
	var buf strings.Builder
	ss := s.newSession(&buf)
	var m message
	if err := json.Unmarshal(body, &m); err != nil {
		_ = ss.send(message{ID: json.RawMessage("null"), Error: &rpcError{codeParse, "parse error: " + err.Error()}})
		return []byte(buf.String())
	}
	ss.answer(ctx, m)
	if buf.Len() == 0 {
		return nil
	}
	return []byte(strings.TrimSpace(buf.String()))
}

func idKey(id json.RawMessage) string {
	var s string
	if json.Unmarshal(id, &s) == nil {
		return s
	}
	return string(id)
}

func (ss *Session) answer(ctx context.Context, m message) {
	notification := len(m.ID) == 0 || string(m.ID) == "null"
	res, err := ss.dispatch(ctx, m)
	if notification {
		return
	}
	if err != nil {
		var re *rpcError
		if !errors.As(err, &re) {
			re = &rpcError{codeInternal, err.Error()}
		}
		_ = ss.send(message{ID: m.ID, Error: re})
		return
	}
	b, err := json.Marshal(res)
	if err != nil {
		_ = ss.send(message{ID: m.ID, Error: &rpcError{codeInternal, err.Error()}})
		return
	}
	_ = ss.send(message{ID: m.ID, Result: b})
}

func (ss *Session) dispatch(ctx context.Context, m message) (any, error) {
	s := ss.srv
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string                     `json:"protocolVersion"`
			Capabilities    map[string]json.RawMessage `json:"capabilities"`
		}
		_ = json.Unmarshal(m.Params, &p)
		ss.capMu.Lock()
		ss.caps = p.Capabilities
		ss.capMu.Unlock()
		v := Versions[0]
		for _, have := range Versions {
			if have == p.ProtocolVersion {
				v = have
			}
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": false},
				"prompts":   map[string]any{"listChanged": false},
				"resources": map[string]any{"listChanged": false, "subscribe": false},
			},
			"serverInfo":   map[string]any{"name": s.Name, "version": s.Version},
			"instructions": s.Instructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "notifications/initialized", "notifications/cancelled", "notifications/roots/list_changed":
		return nil, nil
	case "tools/list":
		tools := []any{}
		for _, t := range s.Tools() {
			tools = append(tools, map[string]any{
				"name":        t.Name,
				"title":       t.Title,
				"description": t.Description,
				"inputSchema": t.InputSchema,
				"annotations": map[string]any{
					"title":           t.Title,
					"readOnlyHint":    t.ReadOnly,
					"destructiveHint": t.Destructive,
					"openWorldHint":   false,
				},
			})
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
			Meta      struct {
				ProgressToken any `json:"progressToken"`
			} `json:"_meta"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, &rpcError{codeInvalidParams, err.Error()}
		}
		t, ok := s.tools[p.Name]
		if !ok {
			return nil, &rpcError{codeInvalidParams, "unknown tool: " + p.Name}
		}
		if p.Arguments == nil {
			p.Arguments = map[string]any{}
		}
		if err := checkArgs(t.InputSchema, p.Arguments); err != nil {
			return toolResult(&Result{Text: err.Error(), IsError: true}), nil
		}
		r, err := t.Handler(ctx, &Call{Args: p.Arguments, session: ss, token: p.Meta.ProgressToken})
		if err != nil {
			// A tool that fails says so to the assistant, which can explain
			// it; it is not a protocol error.
			return toolResult(&Result{Text: err.Error(), IsError: true}), nil
		}
		if r == nil {
			r = &Result{}
		}
		return toolResult(r), nil
	case "prompts/list":
		names := make([]string, 0, len(s.prompts))
		for n := range s.prompts {
			names = append(names, n)
		}
		sort.Strings(names)
		out := []any{}
		for _, n := range names {
			p := s.prompts[n]
			args := []any{}
			for _, a := range p.Arguments {
				args = append(args, map[string]any{"name": a.Name, "description": a.Description, "required": a.Required})
			}
			out = append(out, map[string]any{"name": p.Name, "title": p.Title, "description": p.Description, "arguments": args})
		}
		return map[string]any{"prompts": out}, nil
	case "prompts/get":
		var p struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, &rpcError{codeInvalidParams, err.Error()}
		}
		pr, ok := s.prompts[p.Name]
		if !ok {
			return nil, &rpcError{codeInvalidParams, "unknown prompt: " + p.Name}
		}
		for _, a := range pr.Arguments {
			if a.Required && p.Arguments[a.Name] == "" {
				return nil, &rpcError{codeInvalidParams, "missing argument: " + a.Name}
			}
		}
		return map[string]any{
			"description": pr.Description,
			"messages": []any{map[string]any{"role": "user",
				"content": map[string]any{"type": "text", "text": pr.Text(p.Arguments)}}},
		}, nil
	case "resources/list":
		uris := make([]string, 0, len(s.resources))
		for u := range s.resources {
			uris = append(uris, u)
		}
		sort.Strings(uris)
		out := []any{}
		for _, u := range uris {
			r := s.resources[u]
			out = append(out, map[string]any{"uri": r.URI, "name": r.Name, "description": r.Description, "mimeType": r.MIMEType})
		}
		return map[string]any{"resources": out}, nil
	case "resources/templates/list":
		return map[string]any{"resourceTemplates": []any{}}, nil
	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, &rpcError{codeInvalidParams, err.Error()}
		}
		r, ok := s.resources[p.URI]
		if !ok {
			return nil, &rpcError{codeInvalidParams, "unknown resource: " + p.URI}
		}
		text, err := r.Read(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"contents": []any{map[string]any{"uri": r.URI, "mimeType": r.MIMEType, "text": text}}}, nil
	}
	return nil, &rpcError{codeMethodNotFound, "method not found: " + m.Method}
}

func toolResult(r *Result) map[string]any {
	out := map[string]any{
		"content": []any{map[string]any{"type": "text", "text": r.Text}},
		"isError": r.IsError,
	}
	if r.Structured != nil {
		out["structuredContent"] = r.Structured
	}
	return out
}

// checkArgs checks the arguments against the parts of the schema this
// server writes: required names, known names, and simple types and enums.
func checkArgs(schema map[string]any, args map[string]any) error {
	props, _ := schema["properties"].(map[string]any)
	if req, ok := schema["required"].([]string); ok {
		for _, r := range req {
			if _, ok := args[r]; !ok {
				return fmt.Errorf("missing argument %q", r)
			}
		}
	}
	for k, v := range args {
		p, ok := props[k].(map[string]any)
		if !ok {
			return fmt.Errorf("unknown argument %q", k)
		}
		switch p["type"] {
		case "string":
			s, ok := v.(string)
			if !ok {
				return fmt.Errorf("argument %q must be a string", k)
			}
			if enum, ok := p["enum"].([]string); ok {
				found := false
				for _, e := range enum {
					found = found || e == s
				}
				if !found {
					return fmt.Errorf("argument %q must be one of %s", k, strings.Join(enum, ", "))
				}
			}
		case "boolean":
			if _, ok := v.(bool); !ok {
				return fmt.Errorf("argument %q must be true or false", k)
			}
		case "integer", "number":
			if _, ok := v.(float64); !ok {
				return fmt.Errorf("argument %q must be a number", k)
			}
		}
	}
	return nil
}
