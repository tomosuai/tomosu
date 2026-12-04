// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package indexer

import (
	"regexp"
	"sort"
	"strings"
)

// Agent constructs: calls to model provider SDKs, tool definitions and the
// loops that drive them. They are derived from the language-neutral call,
// function and loop sites every indexer already produces, so each language
// gets them by calling AnnotateAgents at the end of Index.
const (
	SiteModelCall = "model_call" // a call to a model provider SDK
	SiteToolDef   = "tool_def"   // a function or object exposed to a model as a tool
)

// sdk is a model provider SDK, recognised by the modules a file imports.
type sdk struct {
	provider string
	modules  []string // exact module, or prefix when ending in "/" or "."
}

var sdks = []sdk{
	{"openai", []string{"openai", "openai.", "github.com/sashabaranov/go-openai", "github.com/openai/openai-go", "async_openai", "openai_api_rust"}},
	{"anthropic", []string{"anthropic", "anthropic.", "@anthropic-ai/sdk", "@anthropic-ai/", "github.com/anthropics/anthropic-sdk-go", "anthropic_sdk", "misanthropic"}},
	{"gemini", []string{"google.generativeai", "google.genai", "google.genai.", "vertexai", "vertexai.", "@google/generative-ai", "@google/genai", "@google-cloud/vertexai", "google.golang.org/genai", "github.com/google/generative-ai-go/", "gemini_rs", "google_genai"}},
	{"litellm", []string{"litellm"}},
	{"langchain", []string{"langchain", "langchain.", "langchain_", "langchain_openai", "langchain_anthropic", "@langchain/", "github.com/tmc/langchaingo/"}},
	{"llama_index", []string{"llama_index", "llama_index.", "llama_index_", "llamaindex"}},
	{"haystack", []string{"haystack", "haystack.", "haystack_integrations"}},
	{"dspy", []string{"dspy", "dspy."}},
	{"crewai", []string{"crewai", "crewai."}},
	{"autogen", []string{"autogen", "autogen.", "autogen_agentchat", "autogen_ext", "autogen_core"}},
	{"semantic_kernel", []string{"semantic_kernel", "semantic_kernel."}},
	{"pydantic_ai", []string{"pydantic_ai", "pydantic_ai."}},
	{"instructor", []string{"instructor", "instructor."}},
	{"vercel-ai", []string{"ai", "@ai-sdk/"}},
	{"openai-compatible", []string{"groq", "mistralai", "mistralai.", "cohere", "together", "@mistralai/mistralai", "groq-sdk", "ollama", "genai"}},
}

func importsSDK(modules []string, s sdk) bool {
	for _, m := range modules {
		m = strings.ReplaceAll(m, "::", ".")
		for _, want := range s.modules {
			if m == want || strings.HasPrefix(m, want+".") || strings.HasPrefix(m, want+"/") ||
				(strings.HasSuffix(want, "/") || strings.HasSuffix(want, ".") || strings.HasSuffix(want, "_")) && strings.HasPrefix(m, want) {
				return true
			}
		}
	}
	return false
}

// modelOp is a provider call shape: a callee suffix (with `::` and `->`
// read as `.`) and the operation it performs.
type modelOp struct {
	re        *regexp.Regexp
	provider  string // preferred provider; "" means whichever SDK the file imports
	operation string
}

var modelOps = []modelOp{
	{regexp.MustCompile(`(?i)(^|\.)chat\.completions\.(create|stream|parse|new|newstreaming)$`), "openai", "chat"},
	{regexp.MustCompile(`(?i)(^|\.)responses\.(create|stream|parse|new|newstreaming)$`), "openai", "responses"},
	{regexp.MustCompile(`(^|\.)(CreateChatCompletion|CreateChatCompletionStream)$`), "openai", "chat"},
	{regexp.MustCompile(`(^|\.)(CreateCompletion|CreateCompletionStream)$`), "openai", "completion"},
	{regexp.MustCompile(`(?i)(^|\.)completions\.create$`), "", "completion"},
	{regexp.MustCompile(`(?i)(^|\.)messages\.(create|stream|new|newstreaming|batches\.create)$`), "anthropic", "messages"},
	{regexp.MustCompile(`(?i)(^|\.)(generate_content|generate_content_async|generate_content_stream|generatecontent|generatecontentstream|send_message|sendmessage|sendmessagestream)$`), "gemini", "generate"},
	{regexp.MustCompile(`(?i)(^|\.)(embeddings\.(create|new)|embed_content|embedcontent|createembeddings|embed_documents|embed_query)$`), "", "embeddings"},
	{regexp.MustCompile(`^litellm\.(a?completion|a?text_completion|a?embedding|a?responses)$`), "litellm", "completion"},
	{regexp.MustCompile(`(^|\.)(generateText|streamText|generateObject|streamObject|embed|embedMany)$`), "vercel-ai", "generate"},
	{regexp.MustCompile(`(?i)(^|\.)(chat|chat_stream|chat\.complete|chat\.stream|chat\.create|generate)$`), "openai-compatible", "chat"},
	{regexp.MustCompile(`(^|\.)(a?invoke|a?stream|a?batch|GenerateContent|Call)$`), "langchain", "invoke"},
}

// frameworks wrap model providers behind their own objects. Their method
// names (predict, run, complete, chat, query) are too generic to read as model
// calls on their own, so a call counts only when its callee resolves into the
// framework's own module: `self.llm.predict` where self.llm = ChatOpenAI(...)
// resolves to langchain.chat_models.ChatOpenAI.predict.
var frameworks = map[string]*regexp.Regexp{
	"langchain":       regexp.MustCompile(`^langchain(_[a-z_]+)?\.`),
	"llama_index":     regexp.MustCompile(`^llama_index(_[a-z_]+)?\.`),
	"haystack":        regexp.MustCompile(`^haystack(_integrations)?\.`),
	"dspy":            regexp.MustCompile(`^dspy\.`),
	"crewai":          regexp.MustCompile(`^crewai\.`),
	"autogen":         regexp.MustCompile(`^autogen(_agentchat|_ext|_core)?\.`),
	"semantic_kernel": regexp.MustCompile(`^semantic_kernel\.`),
	"pydantic_ai":     regexp.MustCompile(`^pydantic_ai\.`),
	"instructor":      regexp.MustCompile(`^instructor\.`),
}

var frameworkOp = regexp.MustCompile(`\.(a?invoke|a?stream|a?batch|a?predict|a?predict_messages|a?generate|a?generate_prompt|a?call|a?run|run_sync|a?complete|stream_complete|astream_complete|a?chat|stream_chat|astream_chat|a?query|a?retrieve|kickoff|kickoff_async|initiate_chat|a?initiate_chat|generate_reply|a?invoke_prompt|create|create_partial|create_iterable|create_with_completion|forward)$`)

// orchestrators run whole agents or programs (many model and tool calls per
// run), so their calls are agent runs rather than single model calls: a
// per-call timeout is not how they are bounded.
var orchestrators = map[string]bool{"crewai": true, "autogen": true, "pydantic_ai": true, "dspy": true}

// constructors are framework calls that build an object, not ask a model.
var frameworkCtor = regexp.MustCompile(`\.(from_defaults|from_documents|from_llm|from_template|from_messages|from_texts|as_query_engine|as_chat_engine|as_retriever)$`)

// underlyingProvider names the provider a framework class talks to, so
// provider error checks (rate limits, quota) apply through the wrapper.
var underlyingProviders = []struct {
	re       *regexp.Regexp
	provider string
}{
	{regexp.MustCompile(`(?i)(azure)?(chat)?openai|gpt`), "openai"},
	{regexp.MustCompile(`(?i)(chat)?anthropic|claude`), "anthropic"},
	{regexp.MustCompile(`(?i)gemini|vertexai|googlegenerativeai|google_genai|googlegenai`), "gemini"},
	{regexp.MustCompile(`(?i)bedrock`), "bedrock"},
	{regexp.MustCompile(`(?i)ollama`), "ollama"},
	{regexp.MustCompile(`(?i)mistral`), "mistral"},
	{regexp.MustCompile(`(?i)cohere`), "cohere"},
	{regexp.MustCompile(`(?i)groq`), "groq"},
}

func underlyingProvider(callee string) string {
	for _, u := range underlyingProviders {
		if u.re.MatchString(callee) {
			return u.provider
		}
	}
	return ""
}

func frameworkCall(callee string, present []sdk) (string, bool) {
	if !frameworkOp.MatchString(callee) || frameworkCtor.MatchString(callee) {
		return "", false
	}
	for _, s := range present {
		if re, ok := frameworks[s.provider]; ok && re.MatchString(callee) {
			return s.provider, true
		}
	}
	return "", false
}

// rustChainOp handles builder-style Rust clients, where the call is `create`
// and the operation is named earlier in the chain: client.chat().create(req).
func rustChainOp(name string, chain []any) string {
	if name != "create" && name != "create_stream" {
		return ""
	}
	for _, c := range chain {
		switch c {
		case "chat":
			return "chat"
		case "completions":
			return "completion"
		case "embeddings":
			return "embeddings"
		case "responses":
			return "responses"
		case "messages":
			return "messages"
		}
	}
	return ""
}

var (
	tokenLimitKw = []string{"max_tokens", "max_output_tokens", "max_completion_tokens", "maxTokens", "maxOutputTokens", "MaxTokens", "MaxCompletionTokens", "MaxOutputTokens", "max_new_tokens"}
	timeoutKw    = []string{"timeout", "request_timeout", "Timeout", "abortSignal", "signal"}
	retryKw      = []string{"max_retries", "maxRetries", "num_retries", "MaxRetries"}
	toolKw       = []string{"tools", "functions", "tool_choice", "Tools", "Functions"}
	toolDecor    = regexp.MustCompile(`(^|\.)(tool|function_tool|ai_function|kernel_function|mcp_tool)$`)
	toolCall     = regexp.MustCompile(`(^|\.)(tool|registerTool|addTool|add_tool|from_function|FunctionTool|StructuredTool|NewTool|NewFunctionTool)$`)
)

func hasAny(m map[string]any, keys []string) bool {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

func firstValue(m map[string]any, keys []string) (any, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v, true
		}
	}
	return nil, false
}

func asStrings(v any) []string {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	case []string:
		out = x
	}
	return out
}

// AnnotateAgents adds model_call and tool_def sites to a file, marks the
// function and loop sites that contain model calls, and sets the file facts
// model_providers, model_calls, tool_defs and agent_loops. It only adds: no
// existing site or fact is changed, so checks that ignore agent constructs
// behave exactly as before.
func AnnotateAgents(f *File) {
	imports := asStrings(f.Facts["imports"])
	var present []sdk
	for _, s := range sdks {
		if importsSDK(imports, s) {
			present = append(present, s)
		}
	}
	var added []Site
	providers := map[string]bool{}
	var modelLines []int
	tools := int64(0)
	for _, s := range f.Sites {
		switch s.Kind {
		case SiteCall:
			if len(present) > 0 {
				if prov, op, ok := classifyModelCall(s.Facts, present); ok {
					providers[prov] = true
					modelLines = append(modelLines, s.Line)
					added = append(added, Site{Kind: SiteModelCall, Line: s.Line, EndLine: s.EndLine, Col: s.Col, Symbol: s.Symbol, Facts: modelFacts(s.Facts, prov, op)})
				}
			}
			if t, ok := toolFromCall(s.Facts, present); ok {
				tools++
				added = append(added, Site{Kind: SiteToolDef, Line: s.Line, EndLine: s.EndLine, Col: s.Col, Symbol: s.Symbol, Facts: t})
			}
		case SiteFunction:
			if t, ok := toolFromFunction(s.Facts); ok {
				// What the tool's own body calls (logging, metrics), so a rule
				// can tell whether an invocation leaves a record.
				if c, ok := s.Facts["calls"].([]any); ok {
					t["fn_calls"] = c
				} else {
					t["fn_calls"] = []any{}
				}
				tools++
				added = append(added, Site{Kind: SiteToolDef, Line: s.Line, EndLine: s.EndLine, Col: s.Col, Symbol: s.Symbol, Facts: t})
			}
		}
	}
	within := func(s Site) bool {
		for _, l := range modelLines {
			if l >= s.Line && l <= s.EndLine {
				return true
			}
		}
		return false
	}
	agentLoops := int64(0)
	for i := range f.Sites {
		s := &f.Sites[i]
		if s.Kind != SiteLoop && s.Kind != SiteFunction {
			continue
		}
		in := within(*s)
		s.Facts["calls_model"] = in
		if in && s.Kind == SiteLoop {
			agentLoops++
		}
	}
	// A model call inside a loop is an agent step: say whether that loop has
	// an exit other than running forever.
	for i := range added {
		if added[i].Kind != SiteModelCall {
			continue
		}
		loop := innermostLoop(f.Sites, added[i].Line)
		added[i].Facts["in_agent_loop"] = loop != nil
		if loop != nil {
			inf, _ := loop.Facts["infinite"].(bool)
			added[i].Facts["loop_infinite"] = inf
			brk, _ := loop.Facts["breaks"].(bool)
			ret, _ := loop.Facts["returns"].(bool)
			added[i].Facts["loop_breaks"] = brk
			added[i].Facts["loop_returns"] = ret
			added[i].Facts["loop_line"] = int64(loop.Line)
		}
	}
	f.Sites = append(f.Sites, added...)
	// Every call inside a loop body says whether that loop can run forever, so
	// a check on a retry wait can tell `while True` from `for _ in range(5)`.
	for i := range f.Sites {
		s := &f.Sites[i]
		if s.Kind != SiteCall {
			continue
		}
		if loop := innermostLoop(f.Sites, s.Line); loop != nil && s.Line > loop.Line {
			inf, _ := loop.Facts["infinite"].(bool)
			s.Facts["loop_infinite"] = inf
			// A retry loop runs its body again only when the guarded block
			// fails: `for attempt in range(3): try: ...; return`. A call in that
			// block runs once per success, not once per item.
			if exits, ok := loop.Facts["try_exits"].(bool); ok {
				iter, _ := loop.Facts["iter_call"].(string)
				counted, _ := loop.Facts["counted"].(bool) // for (let i = 0; i < n; i++)
				inTry, _ := s.Facts["in_try"].(bool)
				s.Facts["loop_retry"] = exits && inTry && (inf || counted || iter == "range" || iter == "itertools.count")
			}
		}
	}
	if f.Facts == nil {
		f.Facts = map[string]any{}
	}
	names := make([]any, 0, len(providers))
	for p := range providers {
		names = append(names, p)
	}
	sort.Slice(names, func(i, j int) bool { return names[i].(string) < names[j].(string) })
	sdkNames := make([]any, 0, len(present))
	for _, s := range present {
		sdkNames = append(sdkNames, s.provider)
	}
	f.Facts["model_sdks"] = sdkNames
	f.Facts["model_providers"] = names
	f.Facts["model_calls"] = int64(len(modelLines))
	f.Facts["tool_defs"] = tools
	f.Facts["agent_loops"] = agentLoops
}

func innermostLoop(sites []Site, line int) *Site {
	var best *Site
	for i := range sites {
		s := &sites[i]
		if s.Kind != SiteLoop || line < s.Line || line > s.EndLine {
			continue
		}
		if best == nil || s.Line >= best.Line {
			best = s
		}
	}
	return best
}

func normCallee(c string) string {
	c = strings.ReplaceAll(c, "::", ".")
	c = strings.ReplaceAll(c, "->", ".")
	c = strings.ReplaceAll(c, "!", "")
	return c
}

func classifyModelCall(facts map[string]any, present []sdk) (provider, op string, ok bool) {
	callee := normCallee(str(facts["callee"]))
	name := str(facts["name"])
	has := func(p string) bool {
		for _, s := range present {
			if s.provider == p {
				return true
			}
		}
		return false
	}
	pick := func(pref string) (string, bool) {
		if pref != "" && has(pref) {
			return pref, true
		}
		// openai-compatible SDKs (Groq, Mistral, Together, Ollama) share the
		// OpenAI call shape, and LiteLLM and LangChain wrap every provider.
		for _, alt := range []string{"openai", "openai-compatible", "litellm", "langchain"} {
			if (pref == "openai" || pref == "" || pref == "openai-compatible") && has(alt) {
				return alt, true
			}
		}
		if pref == "" && len(present) == 1 {
			return present[0].provider, true
		}
		return "", false
	}
	if op := rustChainOp(name, chainOf(facts)); op != "" {
		if p, ok := pick("openai"); ok {
			return p, op, true
		}
	}
	if p, ok := frameworkCall(callee, present); ok {
		if orchestrators[p] {
			return p, "agent_run", true
		}
		return p, "invoke", true
	}
	for _, m := range modelOps {
		if !m.re.MatchString(callee) {
			continue
		}
		// Generic method names (invoke, chat, generate) are model calls only
		// when the file uses that SDK and nothing more specific matched.
		if m.provider == "langchain" || m.provider == "openai-compatible" {
			if !has(m.provider) {
				continue
			}
			return m.provider, m.operation, true
		}
		if m.provider == "vercel-ai" && !has("vercel-ai") {
			continue
		}
		if p, ok := pick(m.provider); ok {
			return p, m.operation, true
		}
	}
	return "", "", false
}

func chainOf(facts map[string]any) []any {
	c, _ := facts["chain"].([]any)
	return c
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func modelFacts(call map[string]any, provider, op string) map[string]any {
	kwarg, _ := call["kwarg"].(map[string]any)
	if kwarg == nil {
		kwarg = map[string]any{}
	}
	kv, _ := call["kwarg_values"].(map[string]any)
	if kv == nil {
		kv = map[string]any{}
	}
	chain := chainOf(call)
	chainHas := func(names ...string) bool {
		for _, c := range chain {
			for _, n := range names {
				if c == n {
					return true
				}
			}
		}
		return false
	}
	callee := str(call["callee"])
	stream := strings.Contains(strings.ToLower(lastPart(callee)), "stream")
	if v, ok := kv["stream"].(bool); ok && v {
		stream = true
	}
	model := ""
	if v, ok := kv["model"].(string); ok {
		model = v
	} else if v, ok := kv["Model"].(string); ok {
		model = v
	}
	// Framework and SDK clients are usually configured once, where they are
	// built; ChatOpenAI(timeout=30) has a timeout though .predict() names none.
	rk, _ := call["receiver_kwargs"].([]any)
	rkv, _ := call["receiver_kwarg_values"].(map[string]any)
	ctor := map[string]any{}
	for _, k := range rk {
		if ks, ok := k.(string); ok {
			ctor[ks] = true
		}
	}
	under := provider
	if _, wraps := frameworks[provider]; wraps || provider == "litellm" {
		under = underlyingProvider(str(call["receiver_type"]) + " " + callee)
	}
	out := map[string]any{
		"provider":            provider,
		"underlying_provider": under,
		"receiver_type":       str(call["receiver_type"]),
		// A client made by a framework factory (index.as_query_engine(),
		// ServiceContext.from_defaults()) inherits its model settings from
		// elsewhere, so what the factory call names is not its configuration.
		"client_config_known": call["receiver_ctor_known"] == true && !frameworkCtor.MatchString(str(call["receiver_type"])),
		"operation":           op,
		"callee":              callee,
		"model":               model,
		"streaming":           stream,
		"has_timeout":         hasAny(kwarg, timeoutKw) || hasAny(ctor, timeoutKw) || chainHas("with_options", "withOptions", "timeout", "with_config", "with_retry"),
		"has_retry_config":    hasAny(kwarg, retryKw) || hasAny(ctor, retryKw) || chainHas("with_retry", "with_options", "withOptions"),
		"has_token_limit":     hasAny(kwarg, tokenLimitKw) || chainHas("max_tokens", "maxTokens"),
		"has_tools":           hasAny(kwarg, toolKw) || chainHas("tools"),
		"kwargs":              call["kwargs"],
		"has_kwargs_splat":    call["has_kwargs_splat"] == true,
		"kwarg_values":        kv,
		"awaited":             call["awaited"],
		"in_try":              call["in_try"],
		"in_async":            call["in_async"],
		"loop_depth":          call["loop_depth"],
		"function":            call["function"],
	}
	if out["kwargs"] == nil {
		out["kwargs"] = []any{}
	}
	if v, ok := firstValue(kv, retryKw); ok {
		out["max_retries"] = v
	} else if v, ok := firstValue(rkv, retryKw); ok {
		out["max_retries"] = v
	}
	if v, ok := firstValue(kv, timeoutKw); ok {
		out["timeout_value"] = v
	} else if v, ok := firstValue(rkv, timeoutKw); ok {
		out["timeout_value"] = v
	}
	return out
}

func lastPart(c string) string {
	c = normCallee(c)
	if i := strings.LastIndexByte(c, '.'); i >= 0 {
		return c[i+1:]
	}
	return c
}

func toolFromFunction(facts map[string]any) (map[string]any, bool) {
	decs, _ := facts["decorators"].([]any)
	for _, d := range decs {
		dm, _ := d.(map[string]any)
		name := str(dm["name"])
		if toolDecor.MatchString(name) {
			return map[string]any{
				"name": facts["name"], "via": "decorator", "decorator": name,
				"async": facts["async"], "params": facts["params"],
				"function": facts["qualname"],
			}, true
		}
	}
	return nil, false
}

func toolFromCall(facts map[string]any, present []sdk) (map[string]any, bool) {
	callee := normCallee(str(facts["callee"]))
	if !toolCall.MatchString(callee) {
		return nil, false
	}
	name := lastPart(callee)
	// `tool(...)` alone is too common a name: require an agent SDK import,
	// or an MCP-style server receiver for registerTool / server.tool.
	if name == "tool" || name == "from_function" {
		if len(present) == 0 && !strings.Contains(strings.ToLower(callee), "server") && !strings.Contains(strings.ToLower(callee), "mcp") {
			return nil, false
		}
	}
	if str(facts["context_manager"]) != "" {
		return nil, false
	}
	toolName := ""
	if s, ok := facts["first_string"].(string); ok {
		toolName = s
	}
	return map[string]any{
		"name": toolName, "via": "call", "callee": callee,
		"kwargs": facts["kwargs"], "function": facts["function"],
	}, true
}
