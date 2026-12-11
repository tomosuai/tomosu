// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/tomosuai/tomosu/engine/cloudclient"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/ghapp"
	"github.com/tomosuai/tomosu/engine/internal/brand"
	"github.com/tomosuai/tomosu/engine/models"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// redirectOr answers an HTML form with a redirect carrying a message, and an
// API call with JSON.
func redirectOr(w http.ResponseWriter, r *http.Request, to string, code int, msg string, v any) {
	if wantsHTML(r) {
		key := "done"
		if code >= 400 {
			key = "problem"
		}
		sep := "?"
		if strings.Contains(to, "?") {
			sep = "&"
		}
		http.Redirect(w, r, to+sep+key+"="+url.QueryEscape(msg), http.StatusSeeOther)
		return
	}
	if v == nil {
		v = map[string]string{"message": msg}
		if code >= 400 {
			v = map[string]string{"error": msg}
		}
	}
	writeJSON(w, code, v)
}

// --- settings ---

// hiddenSettings are not offered on the Settings page (still settable in
// config.yaml or the environment). The cloud channels are listed, so they can
// be turned off where they are explained.
var hiddenSettings = map[string]bool{}

// settingsProvider is one choice of llm.provider on the Settings page.
type settingsProvider struct{ ID, Label string }

// settingsProviders are the providers offered on the Settings page: every
// provider the engine can send to (models.Catalogue).
func settingsProviders() []settingsProvider {
	out := make([]settingsProvider, 0, len(models.Catalogue))
	for _, p := range models.Catalogue {
		out = append(out, settingsProvider{p.ID, p.Label})
	}
	return out
}

// providerFields says which providers each per-provider field is shown
// for: each provider's own key field, the shared key for the rest, and the
// endpoint for every provider but the Tomosu account.
func providerFields() map[string]string {
	var shared, endpoint []string
	for _, p := range models.Catalogue {
		if p.ID != models.Tomosu {
			endpoint = append(endpoint, p.ID)
		}
		if p.ID != models.Tomosu && p.ID != models.Anthropic && p.ID != models.OpenAI {
			shared = append(shared, p.ID)
		}
	}
	return map[string]string{
		"llm.anthropic_api_key": models.Anthropic,
		"llm.openai_api_key":    models.OpenAI,
		"llm.api_key":           strings.Join(shared, " "),
		"llm.base_url":          strings.Join(endpoint, " "),
	}
}

// providerInfoJSON is, per provider, the note, endpoint and endpoint hint
// the Settings page shows when it is chosen.
func providerInfoJSON() string {
	type info struct {
		Note string `json:"note,omitempty"`
		Base string `json:"base,omitempty"`
	}
	out := map[string]info{}
	for _, p := range models.Catalogue {
		out[p.ID] = info{Note: p.Note, Base: firstNonEmptyStr(p.Base, p.BaseHint)}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func (s *server) settingsPage(w http.ResponseWriter, r *http.Request) {
	if s.consoleOff(w, "settings", "Settings") {
		return
	}
	all := r.URL.Query().Get("all") == "1"
	groups := map[string][]Setting{}
	var order []string
	for _, st := range s.cfg.Console.Settings() {
		if hiddenSettings[st.Key] {
			continue
		}
		if !all {
			e, ok := essentialSettings[st.Key]
			if !ok {
				continue
			}
			st.Group, st.About = e.group, e.about
		}
		st.Stores = indexFieldStores[st.Key]
		st.Providers = providerFields()[st.Key]
		if _, ok := groups[st.Group]; !ok {
			order = append(order, st.Group)
		}
		groups[st.Group] = append(groups[st.Group], st)
	}
	type group struct {
		Name     string
		Settings []Setting
	}
	var gs []group
	for _, g := range order {
		gs = append(gs, group{g, groups[g]})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if !all {
		// Essentials in a fixed, friendly order.
		sort.SliceStable(gs, func(i, j int) bool { return groupRank[gs[i].Name] < groupRank[gs[j].Name] })
		for _, g := range gs {
			sort.SliceStable(g.Settings, func(i, j int) bool {
				return essentialSettings[g.Settings[i].Key].order < essentialSettings[g.Settings[j].Key].order
			})
		}
	}
	recordedAs, person, canName := s.auditIdentity(r)
	_ = pagesTmpl.ExecuteTemplate(w, "settings", map[string]any{"Groups": gs, "All": all, "Done": r.URL.Query().Get("done"), "Problem": r.URL.Query().Get("problem"),
		"RecordedAs": recordedAs, "Person": person, "CanName": canName, "ModelSuggestions": modelSuggestionsJSON(), "ModelLists": settingsModels(), "Providers": settingsProviders(), "CurrentProvider": s.currentProvider(),
		"ProviderInfo": providerInfoJSON(), "FixedModels": fixedModelsJSON(), "CurrentFixed": fixedModels()[s.currentProvider()], "CurrentNote": currentNote(s.currentProvider()), "CurrentBase": currentBase(s.currentProvider()), "CanListModels": s.modelLister() != nil,
		"LegacyKey": s.settingValue("llm.api_key") != "", "LegacyFor": "llm." + s.currentProvider() + "_api_key",
		"IndexGroup": indexGroup, "IndexStore": firstNonEmptyStr(s.settingValue("run.index_store"), "local"), "IndexStores": indexStoreChoices,
		"CanTestIndex": s.indexTester() != nil,
		"Pro":          s.isPro(), "GateOn": s.settingValue("ci_gate.enabled"), "GateMode": s.settingValue("ci_gate.mode")})
}

// essentialSettings are the settings the Settings page shows by default;
// the rest are under "All settings" (and in config.yaml, .env and the
// environment, as always).
var essentialSettings = map[string]struct {
	group, about string
	order        int
}{
	"llm.enabled":              {agentGroup, "Turn " + finding.Agent() + " on with your own model.", 1},
	"llm.provider":             {agentGroup, "Who runs the model: your Tomosu free account, a model provider with your own key, or a server on your machine.", 2},
	"llm.model":                {agentGroup, "The model to use: pick one, or type any name the provider accepts.", 3},
	"llm.anthropic_api_key":    {agentGroup, "Your Anthropic API key.", 4},
	"llm.openai_api_key":       {agentGroup, "Your OpenAI API key.", 5},
	"llm.api_key":              {agentGroup, "Your API key for the chosen provider. Optional for servers on your machine.", 6},
	"llm.base_url":             {agentGroup, "The provider's endpoint. Leave empty for the usual one; set it for a region, a gateway or your own server.", 7},
	"llm.runtime_schedule":     {agentGroup, "When the agent works on what the running engine finds: continuously, on a schedule (new findings wait for the next run), only on matching signals, or only when someone asks on a finding. Applies at once.", 8},
	"llm.runtime_min_severity": {agentGroup, "On matching signals: the lowest severity the agent works on.", 9},
	"llm.runtime_signals":      {agentGroup, "On matching signals: only findings with one of these signals, by id or category, comma-separated (for example R08, E02). Empty: any signal.", 10},
	"llm.max_daily_calls":      {agentGroup, "Most model requests a day, for everything the engine does with the model. When it is used up, findings and rule fixes carry on and the agent starts again at midnight. 0 means no cap.", 11},
	"llm.max_daily_tokens":     {agentGroup, "Most estimated tokens sent to the model a day. 0 means no cap.", 12},
	"run.listen":               {otelGroup, "127.0.0.1 for this computer only, 0.0.0.0 to receive from other machines.", 1},
	"run.otlp_grpc_port":       {otelGroup, "OTLP gRPC port. Empty turns it off.", 2},
	"run.otlp_http_port":       {otelGroup, "OTLP HTTP port. Empty turns it off.", 3},
	"run.otlp_address":         {otelGroup, "Host name your apps use to reach this engine. Leave empty on a single computer.", 4},
	"run.docker_network":       {otelGroup, "In Docker: the network apps join to reach the engine.", 5},
	"run.sources":              {otelGroup, "Optional repo=folder pairs, so findings get ready-to-apply fixes.", 7},
	"run.ingest":               {otelGroup, "On: take in OpenTelemetry data. Paused: drop it as it arrives (counted on Setup health); your collector is never slowed. Applies at once.", 8},
	"run.eval_interval":        {otelGroup, "How often runtime signals are evaluated, for example 1m (default) or 5m. Needs a restart.", 9},
	"run.index_store":          {indexGroup, "Where CI keeps the code indexes. Local: the index folder only. A bucket: the engine pulls new indexes from it into the index folder.", 1},
	"run.index_dir":            {indexGroup, "Folder the engine reads code indexes from. With a bucket, new indexes are copied here. Empty: <data folder>/indexes.", 2},
	"run.index_azure_account":  {indexGroup, "Azure storage account name.", 3},
	"run.index_bucket":         {indexGroup, "Bucket name (S3, Google Cloud Storage) or container name (Azure).", 4},
	"run.index_prefix":         {indexGroup, "Folder inside the bucket. Empty: the top.", 5},
	"run.index_region":         {indexGroup, "Region of the S3 bucket, for example us-east-1.", 6},
	"run.index_endpoint":       {indexGroup, "Only for S3-compatible stores (MinIO, R2, Ceph) or Azurite: their address. Empty for the cloud service itself.", 7},
	"run.index_access_key_id":  {indexGroup, "S3 access key id, or a Google Cloud Storage HMAC access id. Empty on S3: AWS_ACCESS_KEY_ID or the pod's workload identity.", 8},
	"run.index_secret_key":     {indexGroup, "S3 secret access key, or the Google Cloud Storage HMAC secret.", 9},
	"run.index_azure_key":      {indexGroup, "Storage account key. Or leave it empty and give a SAS token.", 10},
	"run.index_azure_sas":      {indexGroup, "SAS token with read and list on the container.", 11},
	"run.index_pull_interval":  {indexGroup, "How often the engine looks for new indexes in the bucket.", 12},
	"run.admins":               {"People", "GitHub logins who can change settings. Empty means repository admins.", 1},
	"cloud.enabled":            {cloudGroup, "Off sends nothing at all to " + brand.DisplayName + " cloud: no learning signals, identity, PRI, fix outcomes, Pro rules, model calls through the cloud or CI/CD check, and sign-in is refused. On: each item below decides. To turn it off for your user account on this computer (all folders), without a running engine: " + brand.BinaryName + " cloud off.", 0},
	"cloud.channels.pri":       {cloudGroup, "Send PRI data to " + brand.DisplayName + " cloud.", 1},
	"cloud.sync_interval":      {cloudGroup, "How often the PRI score refreshes.", 2},
	"cloud.channels.signals":   {cloudGroup, "Send learning signals, with no sign-in: counts of how rules, fixes and the product are used, and what each person did under a look-alike name. No code or file paths. Identity, below, adds who those people are. DO_NOT_TRACK=1 also turns it off. See what is sent on the Shared data page.", 3},
	"cloud.channels.identity":  {cloudGroup, "Also send the logins, user ids and names of people who use this engine (GitHub, GitLab, Bitbucket), their organizations and the names of public repositories. Never private repository names, e-mail addresses, code or paths.", 4},
	"cloud.signals_interval":   {cloudGroup, "How often learning signals are sent.", 5},
	"cloud.license_key":        {cloudGroup, "License key for Pro rules where nobody signs in (servers, CI). Create one in " + brand.DisplayName + " cloud. A sign-in wins.", 6},
	"cloud.channels.outcomes":  {cloudGroup, "Fix safety (paid plan): send what happened to accepted fixes and how their services behaved after the deploy, as codes and numbers only.", 7},
	"fix_safety.auto_revert":   {cloudGroup, "When a fix makes production worse, open its revert pull request by itself; a person still merges it. Off: every revert needs a click.", 8},
	"ci_gate.enabled":          {cloudGroup, "Before a fix pull request opens, one model call through " + brand.DisplayName + " cloud checks that the changes are safe and ready to merge. Nothing opens below 70%. Pro.", 9},
	"ci_gate.mode":             {cloudGroup, "Use " + brand.DisplayName + "'s own review, or add a prompt of your own that says what to check.", 10},
	"ci_gate.prompt":           {cloudGroup, "What you want checked, in your own words. It is added to " + brand.DisplayName + "'s security and safety checks, which always run.", 11},
	"cloud.machine_key":        {cloudGroup, "On: the install id every request carries is a one-way hash of this computer's machine id, the same for every data folder. Off: this install's random id, which is new when the data folder is deleted.", 12},
	"notify.slack_webhook":     {"Alerts", "Slack incoming webhook: a message when a person is needed (a fix made production worse).", 1},
	"notify.email_to":          {"Alerts", "Email addresses for the same alerts, comma-separated.", 2},
	"notify.email_from":        {"Alerts", "Sender address of alert emails.", 3},
	"notify.smtp_url":          {"Alerts", "Mail server: smtp://user:password@host:587.", 4},
	"contrib.repo":             {"Contributions", "Rules repository for contributions (owner/name).", 1},
	"events_days":              {"History", "Days of activity history to keep.", 1},
}

// agentGroup is the Settings section for the agent's own model.
var agentGroup = finding.Agent() + " · your own model (optional)"

// cloudGroup is the Settings section for what is sent to the cloud for PRI.
var cloudGroup = brand.DisplayName + " cloud"

// ciGateGroup is the Settings section for the Pro CI/CD check.
const ciGateGroup = "CI/CD check · before a fix pull request"

// otelGroup is the Settings section for receiving OpenTelemetry data.
const otelGroup = "OpenTelemetry · production data"

// indexGroup is the Settings section for where the code indexes come from.
const indexGroup = "Code indexes · link production to code"

var groupRank = map[string]int{otelGroup: 1, indexGroup: 2, "People": 3, agentGroup: 4, cloudGroup: 5, ciGateGroup: 6, "Contributions": 7, "History": 8}

// indexFieldStores are the storages each code index field applies to; the
// page hides the others' fields (a field not listed is always shown).
var indexFieldStores = map[string]string{
	"run.index_bucket": "s3 gcs azure", "run.index_prefix": "s3 gcs azure", "run.index_region": "s3",
	"run.index_endpoint": "s3 gcs azure", "run.index_azure_account": "azure", "run.index_access_key_id": "s3 gcs",
	"run.index_secret_key": "s3 gcs", "run.index_azure_key": "azure", "run.index_azure_sas": "azure",
	"run.index_pull_interval": "s3 gcs azure",
}

// scheduleChoices label the agent schedules in the Settings dropdown; any
// other saved value (every 6h) is shown as it is.
var scheduleChoices = []struct{ Value, Label string }{
	{"continuous", "Continuously"}, {"hourly", "Every hour"}, {"daily", "Every 24 hours"},
	{"on-signal", "On matching signals"}, {"manual", "Only when asked"},
}

// indexStoreChoices label the storages in the Settings dropdown.
var indexStoreChoices = []struct{ Value, Label string }{
	{"local", "Local folder"}, {"s3", "Amazon S3 (or S3-compatible)"}, {"gcs", "Google Cloud Storage"}, {"azure", "Azure Blob Storage"},
}

func (s *server) apiSettings(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Console == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "needs the running engine"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.cfg.Console.Settings()})
}

// modelSuggestionsJSON is the models offered for each provider, for the
// Settings page's model field.
func modelSuggestionsJSON() string {
	b, _ := json.Marshal(settingsModels())
	return string(b)
}

// settingsModels are the models offered per provider on the Settings page.
func settingsModels() map[string][]string {
	out := map[string][]string{}
	for _, p := range models.Catalogue {
		out[p.ID] = p.Models
	}
	return out
}

// modelChoice is one entry of a provider that offers a fixed list.
type modelChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// fixedModels are, per provider that accepts only listed models (the Tomosu
// free account), the choices with their labels.
func fixedModels() map[string][]modelChoice {
	out := map[string][]modelChoice{}
	for _, p := range models.Catalogue {
		if !p.Fixed {
			continue
		}
		for _, m := range p.Models {
			out[p.ID] = append(out[p.ID], modelChoice{m, p.ModelLabel(m)})
		}
	}
	return out
}

func fixedModelsJSON() string {
	b, _ := json.Marshal(fixedModels())
	return string(b)
}

func currentNote(provider string) string {
	p, _ := models.Lookup(provider)
	return p.Note
}

func currentBase(provider string) string {
	p, _ := models.Lookup(provider)
	return firstNonEmptyStr(p.Base, p.BaseHint)
}

func (s *server) modelLister() ModelLister {
	if s.cfg.Console == nil {
		return nil
	}
	l, _ := s.cfg.Console.(ModelLister)
	return l
}

// listModels asks the provider in the Settings form for its models, without
// saving: Settings' Load models. Only the key goes to the provider.
func (s *server) listModels(w http.ResponseWriter, r *http.Request) {
	l := s.modelLister()
	if l == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "needs the running engine"})
		return
	}
	if _, msg, ok := s.allow(r, scopeAdmin, ""); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": msg})
		return
	}
	_ = r.ParseForm()
	ms, err := l.ListModels(settingsChanges(r))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "Could not load the models: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": ms})
}

// settingValue is a setting's current value as the Settings page shows it.
func (s *server) settingValue(key string) string {
	for _, st := range s.cfg.Console.Settings() {
		if st.Key == key {
			return st.Value
		}
	}
	return ""
}

// isPro reports whether this install is on a Pro plan: signed in to Tomosu
// cloud with one, or, with nobody signed in, a license key. It decides what
// the console shows; Tomosu cloud has the last word on the check itself.
func (s *server) isPro() bool {
	if s.cfg.PRI != nil {
		if st := s.cfg.PRI.Status(); st.SignedIn {
			return st.Plan == cloudclient.PlanPro
		}
	}
	if s.cfg.ProRules != nil {
		st := s.cfg.ProRules.Status()
		return st.Source == cloudclient.ProSourceLicense && st.Entitled
	}
	return false
}

// currentProvider is the configured provider (openai when unset, as the
// engine assumes).
func (s *server) currentProvider() string {
	for _, st := range s.cfg.Console.Settings() {
		if st.Key == "llm.provider" && st.Value != "" {
			return st.Value
		}
	}
	return models.OpenAI
}

func (s *server) saveSettings(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Console == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "needs the running engine"})
		return
	}
	if _, msg, ok := s.allow(r, scopeAdmin, ""); !ok {
		redirectOr(w, r, "/settings", http.StatusUnauthorized, msg, nil)
		return
	}
	_ = r.ParseForm()
	// The name for the audit log is a browser preference, not a setting:
	// remember it first so this save is already recorded under it.
	_, hadName := r.PostForm["actor"]
	named := hadName && s.rememberPerson(r, r.PostFormValue("actor"))
	changes := settingsChanges(r)
	// A model that belongs to another provider (a Claude model with
	// OpenAI) would only fail at the first request: refuse it now.
	if p, ok := changes["llm.provider"]; ok {
		// An endpoint belongs to its provider: switching provider without
		// giving a new one goes back to the new provider's usual endpoint.
		if !strings.EqualFold(strings.TrimSpace(p), s.currentProvider()) {
			if b, given := changes["llm.base_url"]; !given || b == s.settingValue("llm.base_url") {
				changes["llm.base_url"] = ""
			}
		}
		if msg := models.ModelMismatch(p, changes["llm.model"]); msg != "" {
			redirectOr(w, r, "/settings", http.StatusBadRequest, "Nothing saved: "+msg+".", nil)
			return
		}
	}
	if changes["ci_gate.enabled"] == "true" && !s.isPro() {
		redirectOr(w, r, "/settings", http.StatusForbidden, "Nothing saved: the CI/CD check is a Pro feature.", nil)
		return
	}
	res, err := s.cfg.Console.SaveSettings(changes, s.actor(r))
	if err != nil {
		redirectOr(w, r, "/settings", http.StatusBadRequest, err.Error(), nil)
		return
	}
	msg := "Nothing changed."
	if named {
		if who, _, _ := s.auditIdentity(r); who != "" {
			msg = "Changes from this browser are now recorded as " + who + "."
		}
	}
	if len(res.Saved) > 0 {
		msg = "Saved " + strings.Join(res.Saved, ", ") + " to " + res.File
		if res.EnvFile != "" {
			msg += " (secrets to " + res.EnvFile + ")"
		}
		msg += "."
		if res.Restart {
			s.restart.needed.Store(true)
			msg += " Restart the engine to apply it."
		} else {
			msg += " It applies at once."
		}
	}
	redirectOr(w, r, "/settings", http.StatusOK, msg, res)
}

// settingsChanges are the values the Settings form sends.
func settingsChanges(r *http.Request) map[string]string {
	changes := map[string]string{}
	for k, v := range r.PostForm {
		if !strings.HasPrefix(k, "set.") || len(v) == 0 {
			continue
		}
		key := strings.TrimPrefix(k, "set.")
		// An untouched secret field is empty: keep the stored value.
		if v[0] == "" && r.PostFormValue("secret."+key) == "1" {
			continue
		}
		changes[key] = v[0]
	}
	return changes
}

func (s *server) indexTester() IndexStoreTester {
	if s.cfg.Console == nil {
		return nil
	}
	t, _ := s.cfg.Console.(IndexStoreTester)
	return t
}

// testIndexStore checks the code index storage as the form has it, without
// saving: Settings' Test connection.
func (s *server) testIndexStore(w http.ResponseWriter, r *http.Request) {
	t := s.indexTester()
	if t == nil {
		redirectOr(w, r, "/settings", http.StatusNotFound, "needs the running engine", nil)
		return
	}
	if _, msg, ok := s.allow(r, scopeAdmin, ""); !ok {
		redirectOr(w, r, "/settings", http.StatusUnauthorized, msg, nil)
		return
	}
	_ = r.ParseForm()
	res := t.TestIndexStore(settingsChanges(r))
	if !res.OK {
		redirectOr(w, r, "/settings#code-indexes", http.StatusBadGateway, "Test failed (nothing saved): "+res.Problem, res)
		return
	}
	redirectOr(w, r, "/settings#code-indexes", http.StatusOK, res.Message+" Nothing was saved yet.", res)
}

// --- rules catalogue and editor ---

func (s *server) catalogPage(w http.ResponseWriter, r *http.Request) {
	if s.consoleOff(w, "rules", "Rules") {
		return
	}
	q := r.URL.Query()
	origin, text, cat := q.Get("origin"), strings.ToLower(q.Get("q")), q.Get("category")
	kind, lang := q.Get("kind"), q.Get("lang")
	// status: "" shows every rule; "detecting" only those with detection
	// logic, leaving out catalogue entries still waiting for one.
	status := q.Get("status")
	var rows []RuleRow
	type category struct{ ID, Name string }
	cats := map[string]string{}
	langSet := map[string]bool{}
	for _, row := range s.cfg.Console.Rules() {
		if _, seen := cats[row.Category]; !seen || cats[row.Category] == "" {
			cats[row.Category] = row.CategoryName
		}
		for _, l := range row.Languages {
			langSet[l] = true
		}
		if origin != "" && row.Origin != origin || cat != "" && row.Category != cat ||
			text != "" && !strings.Contains(strings.ToLower(row.ID+" "+row.Name+" "+row.CategoryName), text) ||
			kind != "" && row.Kind != kind || lang != "" && !slices.Contains(row.Languages, lang) ||
			!statusMatches(row, status) {
			continue
		}
		rows = append(rows, row)
	}
	var langs []string
	for l := range langSet {
		langs = append(langs, l)
	}
	sort.Strings(langs)
	var cl []category
	for id, name := range cats {
		cl = append(cl, category{id, name})
	}
	sort.Slice(cl, func(i, j int) bool { return cl[i].ID < cl[j].ID })
	card := reportCard(rows)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	pg := paginate(q, "page", len(rows), 25)
	_ = pagesTmpl.ExecuteTemplate(w, "catalog", map[string]any{"Rows": pageOf(rows, pg), "Pager": pg, "Origin": origin, "Q": q.Get("q"), "Category": cat, "Categories": cl,
		"Status": status, "Kind": kind, "Lang": lang, "Languages": langs,
		"Card": card, "Filtered": origin != "" || cat != "" || text != "" || kind != "" || lang != "" || status != "",
		"Done": q.Get("done"), "Problem": q.Get("problem")})
}

// statusMatches applies the rules page's status filter: "" (and "all") means
// every rule, "detecting" the rules with detection logic, "active" includes
// trusted rules, and any other value is matched as written.
func statusMatches(row RuleRow, status string) bool {
	switch status {
	case "", "all":
		return true
	case "detecting":
		return row.Implemented
	case "active":
		return row.Status == "active" || row.Status == "trusted"
	}
	return row.Status == status
}

// RulesCard is the report card on the rules page, for the rules shown by the
// current filter: how much of the catalogue detects, and how its findings
// have been received.
type RulesCard struct {
	Rules, Active, Implemented, Shadow, NotYet int
	Shown, Accepted, Rejected, Producing       int
	AcceptRate                                 string // accepted of reacted, or "—"
	Top, Noisiest                              []RuleRow
}

func reportCard(rows []RuleRow) RulesCard {
	var c RulesCard
	for _, r := range rows {
		c.Rules++
		switch r.Status {
		case "active", "trusted":
			c.Active++
		case "shadow":
			c.Shadow++
		}
		if r.Implemented {
			c.Implemented++
		} else {
			c.NotYet++
		}
		c.Shown += r.Shown
		c.Accepted += r.Accepted
		c.Rejected += r.Rejected
		if r.Shown > 0 {
			c.Producing++
		}
	}
	c.AcceptRate = acceptRate(c.Accepted, c.Rejected)
	top := append([]RuleRow(nil), rows...)
	sort.SliceStable(top, func(i, j int) bool { return top[i].Shown > top[j].Shown })
	for _, r := range top {
		if r.Shown == 0 || len(c.Top) == 5 {
			break
		}
		c.Top = append(c.Top, r)
	}
	noisy := append([]RuleRow(nil), rows...)
	sort.SliceStable(noisy, func(i, j int) bool { return noisy[i].Rejected > noisy[j].Rejected })
	for _, r := range noisy {
		if r.Rejected == 0 || len(c.Noisiest) == 3 {
			break
		}
		c.Noisiest = append(c.Noisiest, r)
	}
	return c
}

func acceptRate(acc, rej int) string {
	if acc+rej == 0 {
		return "—"
	}
	return fmt.Sprintf("%d%%", (acc*100+(acc+rej)/2)/(acc+rej))
}

func (s *server) apiCatalog(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Console == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "needs the running engine"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": s.cfg.Console.Rules()})
}

func (s *server) rulePage(w http.ResponseWriter, r *http.Request) {
	if s.consoleOff(w, "rules", "Rules") {
		return
	}
	d, err := s.cfg.Console.Rule(r.PathValue("id"))
	if err == nil && d == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = pagesTmpl.ExecuteTemplate(w, "rule", map[string]any{"Rule": d, "Error": errString(err), "Done": r.URL.Query().Get("done"), "Problem": r.URL.Query().Get("problem")})
}

func (s *server) ruleAction(w http.ResponseWriter, r *http.Request, f func(id string) (string, string, any, error)) {
	id := r.PathValue("id")
	back := "/rules/catalog/" + url.PathEscape(id)
	if s.cfg.Console == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "needs the running engine"})
		return
	}
	if _, msg, ok := s.allow(r, scopeWrite, ""); !ok {
		redirectOr(w, r, back, http.StatusUnauthorized, msg, nil)
		return
	}
	to, msg, v, err := f(id)
	if err != nil {
		redirectOr(w, r, back, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if to == "" {
		to = back
	}
	redirectOr(w, r, to, http.StatusOK, msg, v)
}

func (s *server) customizeRule(w http.ResponseWriter, r *http.Request) {
	s.ruleAction(w, r, func(id string) (string, string, any, error) {
		nid, err := s.cfg.Console.CustomizeRule(id, s.actor(r))
		return "/rules/catalog/" + url.PathEscape(nid), "Copied to your custom rules as " + nid + ", in shadow. Edit, test and save it below.", map[string]string{"id": nid}, err
	})
}

func testSummary(t *RuleTest) string {
	if t == nil {
		return ""
	}
	m := strconv.Itoa(len(t.Matches)) + " match(es) in your indexed code."
	if t.NoExamples && len(t.Errors) == 0 {
		return "Valid. It has no examples yet: add tests/positive and tests/negative to its folder before making it active. " + m
	}
	if t.OK {
		return "Passes all its examples. " + m
	}
	return "Does not pass: " + strings.Join(append(t.Errors, failing(t.Examples)...), "; ")
}

func failing(lines []string) []string {
	var out []string
	for _, l := range lines {
		if strings.HasPrefix(l, "FAIL") {
			out = append(out, l)
		}
	}
	return out
}

func (s *server) testRule(w http.ResponseWriter, r *http.Request) {
	s.ruleAction(w, r, func(id string) (string, string, any, error) {
		t, err := s.cfg.Console.TestRule(id, r.FormValue("yaml"))
		return "", testSummary(t), t, err
	})
}

func (s *server) saveRule(w http.ResponseWriter, r *http.Request) {
	s.ruleAction(w, r, func(id string) (string, string, any, error) {
		t, err := s.cfg.Console.SaveRule(id, r.FormValue("yaml"), s.actor(r))
		return "", "Saved a new version (in shadow). " + testSummary(t), t, err
	})
}

func (s *server) rollbackRule(w http.ResponseWriter, r *http.Request) {
	s.ruleAction(w, r, func(id string) (string, string, any, error) {
		v, _ := strconv.Atoi(r.FormValue("version"))
		err := s.cfg.Console.RollbackRule(id, v, s.actor(r))
		return "", "Rolled back to version " + strconv.Itoa(v) + ".", nil, err
	})
}

// --- integrations ---

// githubApp is the connected GitHub App, or nil.
func (s *server) githubApp() *ghapp.App {
	if s.cfg.GitHub == nil || s.cfg.GitHub.Store == nil {
		return nil
	}
	return s.cfg.GitHub.Store.App()
}

// connectNext is where connecting or signing in on Connect comes back to:
// the page that sent the person here (Pre-Merge, for example), or Connect.
func connectNext(r *http.Request) string {
	if n := r.URL.Query().Get("next"); n != "" && safeNext(n) == n {
		return n
	}
	return "/integrations"
}

func (s *server) integrationsPage(w http.ResponseWriter, r *http.Request) {
	if s.consoleOff(w, "integrations", "Integrations") {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// GitHub only in the console for now; GitLab and Bitbucket stay
	// available from the command line (`publish`).
	var hosts []Integration
	for _, h := range s.cfg.Console.Integrations() {
		if h.Host == "github" {
			hosts = append(hosts, h)
		}
	}
	data := map[string]any{"Hosts": hosts, "GitHubApp": s.githubApp(), "GH": s.ghStatus(r, connectNext(r)), "Forges": s.forgeStatuses(r, connectNext(r)), "Done": r.URL.Query().Get("done"), "Problem": r.URL.Query().Get("problem")}
	_ = pagesTmpl.ExecuteTemplate(w, "integrations", data)
}

// otelView is what the OpenTelemetry section of Setup health shows: the
// receiver's status, where to send data from where, and how to index a
// service. It is general guidance: no service, repository or other
// customer data appears in it. Nil without the running engine.
func (s *server) otelView(r *http.Request) map[string]any {
	if s.cfg.Runtime == nil {
		return nil
	}
	st := s.cfg.Runtime.Status()
	v := map[string]any{"RT": st, "Product": brand.ProductName}
	indexDir := ""
	if s.cfg.Console != nil {
		indexDir = s.cfg.Console.Indexes().Dir
		v["IndexDir"] = indexDir
	}
	where := hostEnv()
	v["Where"] = where
	v["Machine"], _ = os.Hostname()
	addr, network := "", ""
	if s.cfg.Console != nil {
		addr, network = s.settingValue("run.otlp_address"), s.settingValue("run.docker_network")
	}
	v["Network"] = network
	o := st.OTLP
	if o == nil {
		return v
	}
	local := o.Listen == "127.0.0.1" || o.Listen == "localhost" || o.Listen == "::1"
	v["LocalOnly"] = local
	// The address apps and collectors use. In a container the browser's
	// host (127.0.0.1) is the wrong answer: that is the person's own
	// computer, where another collector may well hold 4317/4318.
	host := addr
	if host == "" {
		switch {
		case where != "":
			host = "<engine address>"
		case local:
			host = "127.0.0.1"
		default:
			host = r.Host
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
		}
	}
	v["OTLPHost"], v["AddressSet"] = host, addr != ""
	v["Snippet"] = collectorSnippet(host, o)
	v["SDKEnv"] = sdkEnv(host, o)
	v["IndexExample"] = indexExample(where, v["Machine"].(string), indexDir)
	return v
}

// indexExample is a worked example, for a made-up repository, of building
// a code index and putting it where this engine reads it, with the
// settings the app must report so the two are linked.
func indexExample(where, machine, indexDir string) string {
	const svc, commit = "payments", "3f9c2e1"
	dir := indexDir
	if dir == "" {
		dir = "<index folder>"
	}
	out := svc + ".json"
	if where == "" {
		out = dir + "/" + svc + ".json"
	}
	var b strings.Builder
	b.WriteString("# 1. Check out the code at the commit that is deployed\n")
	b.WriteString("git clone https://github.com/acme/payments-service.git\ncd payments-service\ngit checkout " + commit + "\n\n")
	b.WriteString("# 2. Build the index (--repo and --commit default to the git origin and HEAD)\n")
	b.WriteString(brand.ProductName + " index . --service " + svc + " --out " + out + "\n")
	switch where {
	case "docker":
		b.WriteString("\n# 3. Copy it into the engine's index folder (picked up within 15 seconds)\n")
		b.WriteString("docker cp " + svc + ".json " + machine + ":" + dir + "/\n")
	case "kubernetes":
		b.WriteString("\n# 3. Copy it into the engine's index folder (picked up within 15 seconds)\n")
		b.WriteString("kubectl cp " + svc + ".json " + machine + ":" + dir + "/\n")
	default:
		b.WriteString("#    written straight into the engine's index folder (picked up within 15 seconds)\n")
	}
	b.WriteString("\n# The app must report the same name and commit\n")
	b.WriteString("OTEL_SERVICE_NAME=" + svc + "\n")
	b.WriteString("OTEL_RESOURCE_ATTRIBUTES=service.version=" + commit + ",deployment.environment.name=prod")
	return b.String()
}

// hostEnv says whether the engine runs in a container: "docker",
// "kubernetes" or "" (straight on a computer).
func hostEnv() string {
	if os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		return "kubernetes"
	}
	for _, f := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(f); err == nil {
			return "docker"
		}
	}
	return ""
}

// sdkEnv is the environment for an OpenTelemetry SDK that sends straight to
// the engine, with no collector in between.
func sdkEnv(host string, o *OTLPInfo) string {
	var b strings.Builder
	if o.HTTPPort != "" {
		b.WriteString("OTEL_EXPORTER_OTLP_ENDPOINT=http://" + host + ":" + o.HTTPPort + "\nOTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf")
	} else {
		b.WriteString("OTEL_EXPORTER_OTLP_ENDPOINT=http://" + host + ":" + o.GRPCPort + "\nOTEL_EXPORTER_OTLP_PROTOCOL=grpc")
	}
	if o.TokenRequired {
		b.WriteString("\nOTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer%20<ingest token>")
	}
	return b.String()
}

func (s *server) testIntegration(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Console == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "needs the running engine"})
		return
	}
	if _, msg, ok := s.allow(r, scopeAdmin, ""); !ok {
		redirectOr(w, r, "/integrations", http.StatusUnauthorized, msg, nil)
		return
	}
	msg, err := s.cfg.Console.TestIntegration(r.PathValue("host"))
	if err != nil {
		redirectOr(w, r, "/integrations", http.StatusBadGateway, err.Error(), nil)
		return
	}
	redirectOr(w, r, "/integrations", http.StatusOK, msg, nil)
}

// --- contributions ---

func (s *server) contributionsPage(w http.ResponseWriter, r *http.Request) {
	if s.consoleOff(w, "contributions", "Contributions") {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	q := r.URL.Query()
	s.refreshProposals(r)
	// Two groups need the user once accepted: a rule Tomosu Agent updated
	// (it drafted the fix the rule lacked) and a new rule it discovered (no
	// rule matched). A rule that passed, with a fix or with guidance, needs
	// nothing unless it is rejected, and then it joins the rejected list.
	queue, list, model, pending := s.queue(r), s.cfg.Console.Contributions(), s.modelQueue(r), s.modelPending(r)
	updated, discovered := byKind(model, "fix-template"), byKind(model, "candidate-rule")
	qp, lp := paginate(q, "qpage", len(queue), 5), paginate(q, "page", len(list), 10)
	up, dp := paginate(q, "upage", len(updated), 5), paginate(q, "dpage", len(discovered), 5)
	// While a proposal waits for its pull request, the page checks again by
	// itself, so the PR number appears once the person creates it.
	waiting := false
	for _, c := range list {
		if strings.HasPrefix(c.Status, "pull request started") {
			waiting = true
		}
	}
	_ = pagesTmpl.ExecuteTemplate(w, "contributions", map[string]any{"Waiting": waiting, "List": pageOf(list, lp), "ListPager": lp, "ListTotal": len(list),
		"Queue": pageOf(queue, qp), "QueuePager": qp, "QueueTotal": len(queue),
		"Updated": pageOf(updated, up), "UpdatedPager": up, "UpdatedTotal": len(updated), "UpdatedPending": len(byKind(pending, "fix-template")),
		"Discovered": pageOf(discovered, dp), "DiscoveredPager": dp, "DiscoveredTotal": len(discovered), "DiscoveredPending": len(byKind(pending, "candidate-rule")),
		"Patterns": s.agentPatterns(), "AgentOn": s.settingValue("llm.enabled") == "true", "Auto": s.autoView(r),
		"Done": r.URL.Query().Get("done"), "Problem": r.URL.Query().Get("problem")})
}

// agentPatterns are accepted agent findings by pattern, when the console
// can turn them into rules.
func (s *server) agentPatterns() []PatternRow {
	if p, ok := s.cfg.Console.(RuleProposer); ok {
		return p.AgentPatterns()
	}
	return nil
}

// proposeRule makes a rule from one accepted pattern and opens it.
func (s *server) proposeRule(w http.ResponseWriter, r *http.Request) {
	p, ok := s.cfg.Console.(RuleProposer)
	if !ok {
		redirectOr(w, r, "/contributions", http.StatusNotFound, "making rules needs the running engine", nil)
		return
	}
	actor, msg, ok := s.allow(r, scopeWrite, "")
	if !ok {
		redirectOr(w, r, "/contributions", http.StatusUnauthorized, msg, nil)
		return
	}
	id, status, err := p.ProposeRule(r.FormValue("pattern"), actor)
	if err != nil {
		redirectOr(w, r, "/contributions", http.StatusBadRequest, "No rule was made: "+err.Error(), nil)
		return
	}
	note := "Rule " + id + " saved in shadow: its tests pass; it is checked but not shown until you make it active."
	if status != "shadow" {
		note = "Rule " + id + " saved as a candidate: its examples are in place, and its condition needs finishing below (" + finding.Agent() + " writes one when it is on)."
	}
	redirectOr(w, r, "/rules/catalog/"+url.PathEscape(id), http.StatusOK, note, map[string]string{"id": id, "status": status})
}

// correctRule copies a rejected finding's rule into the user's rules with
// the rejected code as a negative example, and opens it to edit.
func (s *server) correctRule(w http.ResponseWriter, r *http.Request) {
	c, ok := s.cfg.Console.(RuleCorrector)
	if !ok {
		redirectOr(w, r, "/contributions", http.StatusNotFound, "correcting rules needs the running engine", nil)
		return
	}
	actor, msg, ok := s.allow(r, scopeWrite, "")
	if !ok {
		redirectOr(w, r, "/contributions", http.StatusUnauthorized, msg, nil)
		return
	}
	id, note, err := c.CorrectRule(r.FormValue("finding"), actor)
	if err != nil {
		redirectOr(w, r, "/contributions", http.StatusBadRequest, "The rule was not copied: "+err.Error(), nil)
		return
	}
	redirectOr(w, r, "/rules/catalog/"+url.PathEscape(id), http.StatusOK, note, map[string]string{"id": id, "note": note})
}

// contribKind names a contribution's kind for people.
func contribKind(k string) string {
	switch k {
	case "negative-example":
		return "False positive"
	case "precision-report":
		return "Wrong fix"
	case "candidate-rule":
		return "New rule"
	case "fix-template":
		return "Fix template"
	case "rule":
		return "Rule"
	}
	return k
}

// downloadContribution serves a contribution saved as a file (a bundle).
func (s *server) downloadContribution(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Console == nil {
		http.NotFound(w, r)
		return
	}
	// The file holds code examples: only for people who may make changes.
	if s.session(r) == nil && !s.machineKey(r) {
		http.Redirect(w, r, "/unlock?next=/contributions", http.StatusSeeOther)
		return
	}
	id := r.PathValue("id")
	for _, c := range s.cfg.Console.Contributions() {
		if c.ID == id && strings.HasSuffix(c.Target, ".tar.gz") {
			w.Header().Set("Content-Type", "application/gzip")
			w.Header().Set("Content-Disposition", `attachment; filename="`+c.ID+`.tar.gz"`)
			http.ServeFile(w, r, c.Target)
			return
		}
	}
	http.NotFound(w, r)
}

func (s *server) apiContributions(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Console == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "needs the running engine"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"contributions": s.cfg.Console.Contributions()})
}

// proposalCheck spaces out the look at GitHub for proposals' pull requests.
var proposalCheck struct {
	sync.Mutex
	at time.Time
}

// refreshProposals asks the console to find the pull requests that
// contributions proposed on GitHub became, at most every 30 seconds and
// within a few seconds. It reads GitHub as the signed-in person, else with
// the GitHub App's access to the rules repository, else anonymously.
func (s *server) refreshProposals(r *http.Request) {
	t, ok := s.cfg.Console.(ProposalTracker)
	if !ok {
		return
	}
	proposalCheck.Lock()
	if time.Since(proposalCheck.at) < 30*time.Second {
		proposalCheck.Unlock()
		return
	}
	proposalCheck.at = time.Now()
	proposalCheck.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	tok, _, err := s.GitHubToken(ctx, r)
	if err != nil {
		tok = ""
		p, isProposer := s.cfg.Console.(GitHubProposer)
		if a := s.app(); a != nil && isProposer {
			tok, _ = ghapp.NewClient(a.Hosts()).InstallationToken(ctx, a, p.ContribGitHubRepo())
		}
	}
	t.RefreshProposals(ctx, tok, s.hosts())
}

// signedInContributor is the credit and sign-off of the person signed in
// with GitHub: their name (or login), and their GitHub no-reply address,
// which GitHub links to their account without showing their email.
func (s *server) signedInContributor(r *http.Request) (credit, signoff string) {
	se := s.githubSession(r)
	if se == nil {
		return "", ""
	}
	return contributorFor(se.user, s.hosts().Web)
}

// contributorFor is a GitHub user's credit (name, or login) and sign-off
// with the no-reply address of their GitHub (github.com or Enterprise).
func contributorFor(u ghapp.User, web string) (credit, signoff string) {
	if u.Login == "" {
		return "", ""
	}
	name := strings.TrimSpace(u.Name)
	if name == "" {
		name = u.Login
	}
	host := "github.com"
	if p, err := url.Parse(web); err == nil && p.Host != "" {
		host = p.Host
	}
	mail := u.Login + "@users.noreply." + host
	if u.ID > 0 {
		mail = strconv.FormatInt(u.ID, 10) + "+" + mail
	}
	return name, name + " <" + mail + ">"
}

func (s *server) newContributionPage(w http.ResponseWriter, r *http.Request) {
	if s.consoleOff(w, "contributions", "Contributions") {
		return
	}
	d, err := s.cfg.Console.PrepareContribution(r.URL.Query().Get("from"))
	if d != nil && (d.Credit == "" || d.SignOff == "") {
		credit, signoff := s.contributor(r)
		if d.Credit == "" {
			d.Credit = credit
		}
		if d.SignOff == "" {
			d.SignOff = signoff
		}
	}
	var files []struct{ Path, Content string }
	if d != nil {
		for p, c := range d.Files {
			files = append(files, struct{ Path, Content string }{p, c})
		}
		sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	ghRepo := ""
	if p, ok := s.cfg.Console.(GitHubProposer); ok {
		ghRepo = p.ContribGitHubRepo()
	}
	q := r.URL.Query()
	_ = pagesTmpl.ExecuteTemplate(w, "newcontribution", map[string]any{"Draft": d, "Files": files, "Error": errString(err), "From": q.Get("from"),
		"GitHubRepo": ghRepo, "Problem": q.Get("problem")})
}

func (s *server) submitContribution(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Console == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "needs the running engine"})
		return
	}
	from := r.FormValue("source")
	back := "/contributions/new?from=" + url.QueryEscape(from)
	if _, msg, ok := s.allow(r, scopeWrite, ""); !ok {
		redirectOr(w, r, back, http.StatusUnauthorized, msg, nil)
		return
	}
	_ = r.ParseForm()
	d := ContributionDraft{Source: from, Kind: r.FormValue("kind"), Title: r.FormValue("title"), Body: r.FormValue("body"),
		Target: r.FormValue("target"), SignOff: strings.TrimSpace(r.FormValue("signoff")), Credit: r.FormValue("credit"), Files: map[string]string{}}
	for k, v := range r.PostForm {
		if strings.HasPrefix(k, "file.") && len(v) > 0 {
			d.Files[strings.TrimPrefix(k, "file.")] = v[0]
		}
	}
	if r.FormValue("dco") != "1" || d.SignOff == "" {
		redirectOr(w, r, back, http.StatusBadRequest, "tick the DCO box and give your sign-off (Name <email>) to send a contribution", nil)
		return
	}
	if r.FormValue("how") == "github" {
		p, ok := s.cfg.Console.(GitHubProposer)
		if !ok {
			redirectOr(w, r, back, http.StatusNotFound, "proposing on GitHub needs the running engine", nil)
			return
		}
		link, c, err := p.ProposeOnGitHub(d, s.actor(r))
		if err != nil {
			redirectOr(w, r, back, http.StatusBadRequest, err.Error(), nil)
			return
		}
		s.rememberContributor(d.Credit, d.SignOff)
		if wantsHTML(r) {
			http.Redirect(w, r, link, http.StatusSeeOther)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"contribution": c, "url": link})
		return
	}
	c, err := s.cfg.Console.SubmitContribution(d, s.actor(r))
	if err != nil {
		redirectOr(w, r, back, http.StatusBadRequest, err.Error(), nil)
		return
	}
	s.rememberContributor(d.Credit, d.SignOff)
	msg := "Contribution " + c.ID + ": " + c.Status
	if c.URL != "" {
		msg += " — " + c.URL
	}
	redirectOr(w, r, "/contributions", http.StatusOK, msg, c)
}

const head = `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">`

var pagesTmpl = template.Must(template.Must(pageTmpl.Clone()).Parse(`
{{define "msgs"}}{{with .Done}}<div class="banner good">{{.}}</div>{{end}}{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}{{end}}
{{define "settings"}}` + head + `<title>Settings</title>{{template "style"}}</head><body><main class="wide">
{{template "nav" "settings"}}<div class="pagehead"><div><h1>Settings</h1><div class="sub">{{if .All}}Every setting and where its value comes from.{{else}}Everything else has a sensible default.{{end}} Changes apply after a restart.</div></div>
<div style="display:flex;gap:14px"><a href="/settings/keys">Access keys</a>{{if .All}}<a href="/settings">← Essentials only</a>{{else}}<a href="/settings?all=1">All settings</a>{{end}}</div></div>
{{template "msgs" .}}
<div class="card appearance" style="display:flex;align-items:center;justify-content:space-between;gap:16px;flex-wrap:wrap;margin-bottom:16px"><div><strong>Appearance</strong><div class="muted" style="font-size:13px">For this browser only. System default follows your computer's light or dark setting.</div></div>
<div class="seg" role="radiogroup" aria-label="Theme"><button type="button" role="radio" data-theme-choice="system">System default</button><button type="button" role="radio" data-theme-choice="light">Light</button><button type="button" role="radio" data-theme-choice="dark">Dark</button></div></div>
<form method="post" action="/api/settings"><input type="hidden" name="format" value="html">
{{range .Groups}}{{$isIdx := eq .Name $.IndexGroup}}<h2{{if $isIdx}} id="code-indexes"{{end}}>{{.Name}}</h2><div class="card table"><table><tr><th>Setting</th><th>Value</th>{{if $.All}}<th>From</th>{{end}}</tr>
{{range .Settings}}<tr{{if eq .Key "ci_gate.mode"}} data-gate="mode"{{if or (not $.Pro) (ne $.GateOn "true")}} hidden{{end}}{{end}}{{if eq .Key "ci_gate.prompt"}} data-gate="prompt"{{if or (not $.Pro) (ne $.GateOn "true") (ne $.GateMode "custom")}} hidden{{end}}{{end}}{{if and .Stores (not $.All)}} data-store="{{.Stores}}"{{if not (hasword .Stores $.IndexStore)}} hidden{{end}}{{end}}{{if and .Providers (not $.All)}} data-providers="{{.Providers}}"{{if not (hasword .Providers $.CurrentProvider)}} hidden{{end}}{{end}}><td><strong>{{.Key}}</strong><div class="muted" style="font-size:12px">{{.About}}</div>{{if $.All}}<div class="code muted">{{.Variable}}</div>{{end}}</td>
<td>{{if .FromEnv}}<span class="code">{{.Value}}</span><div class="chip" title="Set by an environment variable; change it where the engine is started">environment override</div>
{{else if .Secret}}<input type="password" name="set.{{.Key}}" placeholder="{{if .Value}}{{.Value}} (leave empty to keep){{else if and $.LegacyKey (eq .Key $.LegacyFor)}}using the key saved before (leave empty to keep){{else}}not set{{end}}" autocomplete="off"><input type="hidden" name="secret.{{.Key}}" value="1">
{{else if eq .Key "llm.enabled"}}<select name="set.{{.Key}}" id="agent" data-was="{{.Value}}" data-off-warn="Turn {{product}} Intelligence off? Scans will use rules only: you won't get {{product}} Intelligence for broader reliability categories, checked findings or drafted fixes."><option value="false"{{if ne .Value "true"}} selected{{end}}>Off</option><option value="true"{{if eq .Value "true"}} selected{{end}}>On</option></select>{{if ne .Value "true"}}<div class="offwarn">Off: scans use rules only. You won't get {{product}} Intelligence for broader reliability categories.</div>{{end}}
{{else if or (eq .Key "cloud.enabled") (eq .Key "cloud.machine_key") (eq .Key "cloud.channels.pri") (eq .Key "cloud.channels.signals") (eq .Key "cloud.channels.identity") (eq .Key "cloud.channels.outcomes")}}<select name="set.{{.Key}}"><option value="true"{{if ne .Value "false"}} selected{{end}}>On</option><option value="false"{{if eq .Value "false"}} selected{{end}}>Off</option></select>
{{else if eq .Key "cloud.signals_interval"}}<select name="set.{{.Key}}">{{$v := .Value}}{{$known := false}}{{range $o := list "15m" "30m" "1h" "6h" "24h"}}<option value="{{$o}}"{{if eq $o $v}} selected{{$known = true}}{{end}}>{{if eq $o "15m"}}Every 15 minutes{{else if eq $o "30m"}}Every 30 minutes{{else if eq $o "1h"}}Every hour{{else if eq $o "6h"}}Every 6 hours{{else}}Every day{{end}}</option>{{end}}{{if not $known}}<option value="{{$v}}" selected>Every {{$v}}</option>{{end}}</select>
{{else if eq .Key "ci_gate.enabled"}}{{if $.Pro}}<select name="set.{{.Key}}" id="cigate-on"><option value="false"{{if ne .Value "true"}} selected{{end}}>Off</option><option value="true"{{if eq .Value "true"}} selected{{end}}>On</option></select>{{else}}<div class="muted">{{template "lockicon"}} A Pro feature · <a href="/prorules">Unlock to get this feature</a></div>{{end}}
{{else if eq .Key "llm.runtime_schedule"}}{{$v := .Value}}<select name="set.{{.Key}}" id="agent-schedule" class="fixedsel">{{$known := false}}{{range $o := scheduleChoices}}<option value="{{$o.Value}}"{{if eq $o.Value $v}} selected{{$known = true}}{{end}}>{{$o.Label}}</option>{{end}}{{if and $v (not $known)}}<option value="{{$v}}" selected>{{$v}}</option>{{end}}</select>
{{else if eq .Key "llm.runtime_min_severity"}}<select name="set.{{.Key}}" class="fixedsel"><option value="critical"{{if eq .Value "critical"}} selected{{end}}>Critical</option><option value="high"{{if eq .Value "high"}} selected{{end}}>High and Critical</option><option value="low"{{if eq .Value "low"}} selected{{end}}>Any severity</option></select>
{{else if eq .Key "run.ingest"}}<select name="set.{{.Key}}" id="ingest" class="fixedsel"><option value="on"{{if ne .Value "paused"}} selected{{end}}>On</option><option value="paused"{{if eq .Value "paused"}} selected{{end}}>Paused</option></select>
{{else if eq .Key "ci_gate.mode"}}{{if $.Pro}}<select name="set.{{.Key}}" id="cigate-mode" class="fixedsel"><option value="tomosu"{{if ne .Value "custom"}} selected{{end}}>{{product}}'s intelligent CI/CD</option><option value="custom"{{if eq .Value "custom"}} selected{{end}}>My own CI/CD (a prompt I write)</option></select>{{end}}
{{else if eq .Key "ci_gate.prompt"}}{{if $.Pro}}<textarea name="set.{{.Key}}" id="cigate-prompt" rows="6" maxlength="4000" style="width:100%;max-width:640px" placeholder="For example: Reject any change that touches authentication or payments. Every change that adds a network call must set a timeout. Do not add new dependencies.">{{.Value}}</textarea><div class="muted" style="font-size:12px">Up to 4,000 characters. Only used when "My own CI/CD" is chosen.</div>{{end}}
{{else if eq .Key "fix_safety.auto_revert"}}<select name="set.{{.Key}}"><option value="false"{{if ne .Value "true"}} selected{{end}}>Off</option><option value="true"{{if eq .Value "true"}} selected{{end}}>On</option></select>
{{else if and (eq .Key "run.index_store") (not $.All)}}<select name="set.{{.Key}}" id="index-store" class="fixedsel">{{$v := $.IndexStore}}{{$known := false}}{{range $.IndexStores}}<option value="{{.Value}}"{{if eq .Value $v}} selected{{$known = true}}{{end}}>{{.Label}}</option>{{end}}{{if not $known}}<option value="{{$v}}" selected>{{$v}}</option>{{end}}</select>
{{else if and (eq .Key "run.index_pull_interval") (not $.All)}}<select name="set.{{.Key}}">{{$v := or .Value "1m0s"}}{{$known := false}}{{range $o := list "30s" "1m0s" "5m0s" "15m0s" "1h0m0s"}}<option value="{{$o}}"{{if eq $o $v}} selected{{$known = true}}{{end}}>{{if eq $o "30s"}}Every 30 seconds{{else if eq $o "1m0s"}}Every minute{{else if eq $o "5m0s"}}Every 5 minutes{{else if eq $o "15m0s"}}Every 15 minutes{{else}}Every hour{{end}}</option>{{end}}{{if not $known}}<option value="{{$v}}" selected>Every {{$v}}</option>{{end}}</select>
{{else if eq .Key "llm.provider"}}<select name="set.{{.Key}}" id="llm-provider" class="fixedsel" data-models="{{$.ModelSuggestions}}" data-info="{{$.ProviderInfo}}">{{$v := $.CurrentProvider}}{{$known := false}}{{range $p := $.Providers}}<option value="{{$p.ID}}"{{if eq $p.ID $v}} selected{{$known = true}}{{end}}>{{$p.Label}}</option>{{end}}{{if and $v (not $known)}}<option selected>{{$v}}</option>{{end}}</select><div class="muted" id="llm-provider-note" style="font-size:12px;margin-top:4px;max-width:520px">{{$.CurrentNote}}</div>
{{else if eq .Key "llm.model"}}{{$fixed := $.CurrentFixed}}<select name="set.{{.Key}}" id="llm-model-fixed" class="fixedsel" data-fixed="{{$.FixedModels}}"{{if not $fixed}} hidden disabled{{end}}>{{$v := .Value}}{{range $fixed}}<option value="{{.Value}}"{{if eq .Value $v}} selected{{end}}>{{.Label}}</option>{{end}}</select><span id="llm-model-free"{{if $fixed}} hidden{{end}}><input type="text" name="set.{{.Key}}" id="llm-model" style="width:260px;max-width:100%" list="llm-model-list" value="{{.Value}}" autocomplete="off" spellcheck="false"{{if $fixed}} disabled{{end}}><datalist id="llm-model-list">{{range index $.ModelLists $.CurrentProvider}}<option value="{{.}}">{{end}}</datalist>{{if $.CanListModels}} <button class="secondary compact" type="button" id="llm-load-models" data-busy="Loading…">Load models</button><div class="muted" id="llm-models-msg" style="font-size:12px;margin-top:4px">Pick a suggestion or type any model name. Load models asks the provider for its full list (only your key is sent).</div>{{end}}</span>
{{else if eq .Key "llm.base_url"}}<input type="text" name="set.{{.Key}}" id="llm-base" value="{{.Value}}" placeholder="{{$.CurrentBase}}" autocomplete="off" spellcheck="false">
{{else}}<input type="text" name="set.{{.Key}}" value="{{.Value}}">{{end}}</td>
{{if $.All}}<td class="muted">{{.Source}}</td>{{end}}</tr>{{end}}</table>
{{if and $isIdx $.CanTestIndex (not $.All)}}<div class="idxtest"><button class="secondary compact" type="submit" formaction="/settings/index-store/test" data-busy="Testing…">Test connection</button><span class="muted">Checks these values without saving: lists the bucket (or folder) and counts the code indexes. CI uploads them with <span class="code">{{product}} index push --to &lt;location&gt; &lt;folder&gt;</span>.</span></div>{{end}}</div>{{end}}
<div class="card" style="margin-top:12px">
{{if .CanName}}<label>Your name, for the audit log (optional)<input type="text" name="actor" maxlength="80" value="{{.Person}}" placeholder="for example Ana"></label>{{with .RecordedAs}}<div class="muted" style="font-size:12px;margin-bottom:8px">Changes from this browser are recorded as <strong>{{.}}</strong>.</div>{{end}}
{{else}}<div class="muted" style="margin-bottom:8px">Changes are recorded in the audit log as <strong>{{.RecordedAs}}</strong>, the GitHub account you signed in with.</div>{{end}}
<button type="submit">Validate and save</button><div class="muted" style="font-size:12px">Nothing is saved unless every value is valid.</div></div>
</form><footer class="muted" style="font-size:12px;margin-top:16px">{{attribution}}</footer></main></body></html>{{end}}

{{define "catalog"}}` + head + `<title>Community Rules</title>{{template "style"}}</head><body><main class="wide">
{{template "nav" "rules"}}<div class="pagehead"><div><h1>Community Rules</h1><div class="sub">Shipped rules, your own rules and rules made from accepted {{product}} Agent findings. Pro rules are under <a href="/prorules">Pro Rules</a>.</div></div><div><a class="btn" href="/rules/new">+ New rule</a></div></div>
{{template "msgs" .}}
<form class="chips" method="get"><select name="origin" data-autosubmit><option value="">All origins</option>{{range $o := list "shipped" "custom" "proposed"}}<option{{if eq $o $.Origin}} selected{{end}}>{{$o}}</option>{{end}}</select>
<select name="status" data-autosubmit>{{range $s := list "" "detecting" "active" "shadow" "candidate" "deferred"}}<option value="{{$s}}"{{if eq $s $.Status}} selected{{end}}>{{if eq $s ""}}All statuses{{else if eq $s "detecting"}}Rules that detect{{else}}{{$s}}{{end}}</option>{{end}}</select>
<select name="kind" data-autosubmit><option value="">Pre-merge and runtime</option>{{range $k := list "pre-merge" "runtime"}}<option{{if eq $k $.Kind}} selected{{end}}>{{$k}}</option>{{end}}</select>
<select name="lang" data-autosubmit><option value="">All languages</option>{{range .Languages}}<option{{if eq . $.Lang}} selected{{end}}>{{.}}</option>{{end}}</select>
<select name="category" data-autosubmit><option value="">All categories</option>{{range .Categories}}<option value="{{.ID}}"{{if eq .ID $.Category}} selected{{end}}>{{.ID}} · {{or .Name .ID}}</option>{{end}}</select>
<input type="text" name="q" value="{{.Q}}" placeholder="Search id, name or category"><button class="secondary" type="submit">Filter</button></form>
{{with .Card}}<h2>Report card{{if $.Filtered}} <span class="muted" style="font-size:14px;font-weight:400">for the rules matching this filter</span>{{end}}</h2>
<div class="tiles">
<div class="tile"><b>{{.Rules}}</b><span>rules</span></div>
<div class="tile"><b>{{.Active}}</b><span>active</span></div>
<div class="tile"><b>{{.Implemented}}</b><span>with detection{{if .Shadow}} ({{.Shadow}} in shadow){{end}}</span></div>
<div class="tile"><b>{{.NotYet}}</b><span>catalogued, no detection yet</span></div>
<div class="tile"><b>{{.Shown}}</b><span>findings shown, by {{.Producing}} rule{{if ne .Producing 1}}s{{end}}</span></div>
<div class="tile"><b>{{.Accepted}}</b><span>accepted</span></div>
<div class="tile"><b>{{.Rejected}}</b><span>rejected</span></div>
<div class="tile"><b>{{.AcceptRate}}</b><span>accepted of those reacted to</span></div>
</div>
{{if or .Top .Noisiest}}<div class="grid2" style="margin-top:12px;align-items:start">
{{with .Top}}<div class="card table"><table><tr><th>Most findings</th><th class="num">Shown</th><th class="num">Accepted</th><th class="num">Rejected</th></tr>
{{range .}}<tr><td><a href="/rules/catalog/{{.ID}}">{{.Name}}</a><div class="muted code">{{.ID}}</div></td><td class="num">{{.Shown}}</td><td class="num">{{.Accepted}}</td><td class="num">{{.Rejected}}</td></tr>{{end}}</table></div>{{end}}
{{with .Noisiest}}<div class="card table"><table><tr><th>Most rejected (check these first)</th><th class="num">Rejected</th><th class="num">Shown</th></tr>
{{range .}}<tr><td><a href="/rules/catalog/{{.ID}}">{{.Name}}</a><div class="muted code">{{.ID}}</div></td><td class="num">{{.Rejected}}</td><td class="num">{{.Shown}}</td></tr>{{end}}</table></div>{{end}}
</div>{{end}}{{end}}
<h2>Rules</h2>
<div class="card table"><table><tr><th>Rule</th><th>Category</th><th>Kind</th><th>Origin</th><th>Status</th><th class="num">Shown</th><th class="num">Accepted</th><th class="num">Rejected</th></tr>
{{range .Rows}}<tr><td><a href="/rules/catalog/{{.ID}}">{{.ID}}</a><div class="muted">{{.Name}}{{if .Pro}} · Pro (logic hidden){{end}}</div></td><td>{{or .CategoryName .Category}}<div class="muted code">{{.Category}}</div></td><td>{{.Kind}}{{with .Languages}}<div class="muted">{{join . ", "}}</div>{{end}}</td><td>{{.Origin}}</td><td>{{.Status}}{{if not .Implemented}} · not implemented{{end}}</td>
<td class="num">{{.Shown}}</td><td class="num">{{.Accepted}}</td><td class="num">{{.Rejected}}</td></tr>{{else}}<tr><td colspan="7" class="muted">No rule matches.</td></tr>{{end}}</table></div>
{{template "pager" .Pager}}
</main></body></html>{{end}}

{{define "rule"}}` + head + `<title>Rule</title>{{template "style"}}</head><body><main class="wide">
{{template "nav" "rules"}}<p><a href="/rules/catalog">← All rules</a></p>
{{with .Error}}<div class="banner bad">{{.}}</div>{{end}}{{template "msgs" .}}
{{with .Rule}}<div class="chips"><span class="chip">{{.Origin}}</span><span class="chip">{{.Status}}</span><span class="chip">{{.Category}} · {{or .CategoryName "category"}}</span><span class="chip">tier {{.Tier}}</span></div>
<h1>{{.Name}}</h1><div class="code muted">{{.ID}}</div>
<div class="card" style="margin-top:12px"><dl><dt>Risk</dt><dd>{{.Risk}}</dd><dt>Prevents</dt><dd>{{.Prevents}}</dd><dt>Fix</dt><dd>{{.Fix}}</dd>{{if .Notes}}<dt>Status note</dt><dd>{{.Notes}}</dd>{{end}}<dt>Track record</dt><dd>shown {{.Shown}}, accepted {{.Accepted}}, rejected {{.Rejected}}</dd>{{with .Publisher}}<dt>Comes from</dt><dd>{{.}}</dd>{{end}}{{with .Defined}}<dt>Defined in</dt><dd>{{range $i, $f := .}}{{if $i}}, then {{end}}<span class="code">{{$f}}</span>{{end}}</dd>{{end}}</dl></div>
{{if .Pro}}<div class="banner">This is a Pro rule: its detection logic is never shown. You can still see its findings and their fixes.</div>
{{else if .Editable}}{{with .Examples}}<h2>Examples</h2><div class="muted" style="margin-bottom:8px">{{if eq $.Rule.Origin "proposed"}}Made from accepted findings: the code people accepted is what it flags; the checked fix is what passes.{{else}}The rule's test examples.{{end}}</div>
<div class="grid2">{{range .}}<div class="card"><span class="chip">{{if eq .Kind "flags"}}flags{{else}}passes{{end}}</span> <span class="code muted">{{.File}}</span><pre class="diff"><span>{{.Code}}</span></pre></div>{{end}}</div>{{end}}
<h2>Edit (saved in shadow; making it active is your decision)</h2>
<form method="post" action="/api/rules/catalog/{{.ID}}/test"><input type="hidden" name="format" value="html">
<textarea name="yaml" rows="24" style="width:100%;font:12px/1.5 ui-monospace,Menlo,monospace">{{.YAML}}</textarea>

<div class="chips"><button type="submit">Test on its examples and my code</button><button class="secondary" type="submit" formaction="/api/rules/catalog/{{.ID}}/save">Validate, test and save</button></div></form>
{{with .Versions}}<h2>Versions</h2><div class="card table"><table>{{range .}}<tr><td>v{{.Version}}</td><td>{{when .At}}</td><td>{{.Actor}}</td><td><form method="post" action="/api/rules/catalog/{{$.Rule.ID}}/rollback" style="display:flex;gap:6px"><input type="hidden" name="format" value="html"><input type="hidden" name="version" value="{{.Version}}"><button class="secondary" type="submit">Roll back</button></form></td></tr>{{end}}</table></div>{{end}}
<p><a href="/contributions/new?from=rule:{{.ID}}">Contribute this rule</a></p>
{{else}}<h2>Definition</h2><pre class="diff"><span>{{.YAML}}</span></pre>
<form method="post" action="/api/rules/catalog/{{.ID}}/customize"><input type="hidden" name="format" value="html"><button type="submit">Customize (copy to my rules)</button></form>{{end}}
{{end}}</main></body></html>{{end}}

{{define "integrations"}}` + head + `<title>Connect</title>{{template "style"}}</head><body><main class="wide">
{{template "nav" "integrations"}}<div class="pagehead"><div><h1>Connect</h1>
<div class="sub">Connect your code. Production data is set up on <a href="/health#otel">Setup health</a>.</div></div></div>
{{template "msgs" .}}
{{template "ghstatus" .GH}}
{{range .Forges}}{{template "forgestatus" .}}{{end}}
<div class="card panel"><div class="panel-head"><span class="picon"><svg viewBox="0 0 24 24"><path d="M3 12h4l3-8 4 16 3-8h4"/></svg></span><div><h2>Production: OpenTelemetry <span class="muted" style="font-weight:400">· runtime</span></h2><div class="muted">Whether data is arriving, where to send it and step-by-step instructions are on Setup health.</div></div><a class="btn secondary" href="/health#otel">Setup health</a></div></div>
</main></body></html>{{end}}

{{define "contributions"}}` + head + `<title>Contributions</title>{{template "style"}}</head><body{{if .Waiting}} data-autorefresh="45"{{end}}><main class="wide">
{{template "nav" "contributions"}}<div class="pagehead"><div><h1>Contributions</h1>
<div class="sub">Turn reviewed findings into better rules. Nothing is sent until you choose.</div></div></div>
{{template "msgs" .}}
{{with .Auto}}<div class="card autocontrib"><div><h3 style="margin:0 0 4px">Auto Contribute</h3><div class="muted">Plans everything not yet sent, cleaned and tested, as one pull request to <span class="code">{{.Repo}}</span>. You check the plan first.</div></div>
<form method="post" action="/contribute/plan" class="autoform" data-task-form><input type="hidden" name="format" value="html"><button type="submit"{{if not .Ready}} disabled title="Nothing new to send"{{end}}>Auto Contribute ({{.Ready}})</button></form></div>{{end}}
<h2>Rejected findings → your rules{{with .QueueTotal}} ({{.}}){{end}}</h2>
<div class="muted">Each one can make its rule more precise.</div>
<div class="card table"><table><tr><th>Rejected</th><th>Finding</th><th>Group</th><th>Why</th><th>Becomes</th><th></th></tr>
{{range .Queue}}<tr><td style="white-space:nowrap">{{when .At}}{{with .By}}<div class="muted">{{.}}</div>{{end}}</td><td><a href="/findings/{{.FindingID}}">{{or .Name .CheckID}}</a><div class="muted code">{{.CheckID}}{{with .File}} · {{.}}{{end}}{{if .Line}}:{{.Line}}{{end}}</div></td><td>{{with .Route}}<span class="tag route {{.}}">{{routename .}}</span>{{end}}</td><td>{{reasonlabel .Reason}}{{with .Note}}<div class="muted clamp" data-lines="1">{{.}}</div>{{end}}</td><td>{{if eq .Kind "precision-report"}}a wrong-fix report{{else}}a negative example{{end}}</td><td><div class="icons" style="gap:8px;justify-content:flex-end">{{if not (hasprefix .CheckID "ai.")}}<form method="post" action="/api/contributions/correct" class="inline"><input type="hidden" name="format" value="html"><input type="hidden" name="finding" value="{{.FindingID}}"><button type="submit" class="compact" data-busy="{{if $.AgentOn}}Correcting and testing…{{else}}Copying the rule…{{end}}">{{if $.AgentOn}}Correct with {{product}} Agent{{else}}Correct the rule{{end}}</button></form>{{end}}</div></td></tr>
{{else}}<tr><td colspan="6" class="muted">Nothing waiting. Reject a finding as a false positive or with a wrong fix and it appears here.</td></tr>{{end}}</table></div>
{{template "pager" .QueuePager}}

<h2 id="updated">{{routename "model-fix"}}{{with .UpdatedTotal}} ({{.}}){{end}}</h2>
<div class="muted">Fixes {{product}} Agent drafted for a rule, accepted by your team.</div>
<div class="card table"><table><tr><th>Accepted</th><th>Finding</th><th>Becomes</th><th></th></tr>
{{range .Updated}}<tr><td style="white-space:nowrap">{{when .At}}{{with .By}}<div class="muted">{{.}}</div>{{end}}</td><td><a href="/findings/{{.FindingID}}">{{or .Name .CheckID}}</a><div class="muted code">{{.CheckID}}{{with .File}} · {{.}}{{end}}{{if .Line}}:{{.Line}}{{end}}</div></td><td>a fix for this rule</td><td style="text-align:right"><a href="/contributions/new?from=finding:{{.FindingID}}">Review and send →</a></td></tr>
{{else}}<tr><td colspan="4" class="muted">{{if .UpdatedPending}}None accepted yet: {{.UpdatedPending}} wait for a decision on the <a href="/findings?how=model-fix">Findings</a> page.{{else}}Nothing yet. Accept a fix {{product}} Agent drafted for a rule and it appears here.{{end}}</td></tr>{{end}}</table></div>
{{template "pager" .UpdatedPager}}

<h2 id="discovered">{{routename "model-found"}}{{with .DiscoveredTotal}} ({{.}}){{end}}</h2>
<div class="muted">Problems {{product}} Agent found where no rule matched, accepted by your team.</div>
<div class="card table"><table><tr><th>Accepted</th><th>Finding</th><th>Becomes</th><th></th></tr>
{{range .Discovered}}<tr><td style="white-space:nowrap">{{when .At}}{{with .By}}<div class="muted">{{.}}</div>{{end}}</td><td><a href="/findings/{{.FindingID}}">{{or .Name .CheckID}}</a><div class="muted code">{{.CheckID}}{{with .File}} · {{.}}{{end}}{{if .Line}}:{{.Line}}{{end}}</div></td><td>a candidate rule</td><td style="text-align:right"><a href="/contributions/new?from=finding:{{.FindingID}}">Review and send →</a></td></tr>
{{else}}<tr><td colspan="4" class="muted">{{if .DiscoveredPending}}None accepted yet: {{.DiscoveredPending}} wait for a decision on the <a href="/findings?how=model-found">Findings</a> page.{{else}}Nothing yet. Accept a finding {{product}} Agent discovered and it appears here.{{end}}</td></tr>{{end}}</table></div>
{{template "pager" .DiscoveredPager}}
{{with .Patterns}}<h3>By pattern → your rules</h3>
<div class="muted">Turn a repeated pattern into a rule of your own. New rules start hidden until you activate them.</div>
<div class="card table"><table><tr><th>Pattern</th><th class="num">Accepted</th><th>Rule</th><th></th></tr>
{{range .}}<tr><td>{{.Title}}<div class="muted">{{.Category}}{{with .CategoryName}} · {{.}}{{end}}</div></td><td class="num">{{.Accepted}}{{if .Rejected}} <span class="muted">({{.Rejected}} rejected)</span>{{end}}</td>
<td>{{if .RuleID}}<a href="/rules/catalog/{{.RuleID}}" class="code">{{.RuleID}}</a> <span class="chip">{{.RuleStatus}}</span>{{else}}<span class="muted">none yet</span>{{end}}</td>
<td>{{if .RuleID}}<a class="btn secondary compact" href="/rules/catalog/{{.RuleID}}">View rule</a>{{else}}<form method="post" action="/api/contributions/propose" class="inline"><input type="hidden" name="format" value="html"><input type="hidden" name="pattern" value="{{.Key}}"><button type="submit" class="compact" data-busy="Making the rule…">Make a rule</button></form>{{end}}</td></tr>{{end}}</table></div>{{end}}

<h2>Sent and saved{{with .ListTotal}} ({{.}}){{end}}</h2>
<div class="muted">Contributions you proposed or saved. To start one from your own rules, open a <a href="/rules/catalog?origin=custom">custom</a> or <a href="/rules/catalog?origin=proposed">proposed</a> rule and choose Contribute this rule.</div>
<div class="card table"><table><tr><th>When</th><th>Contribution</th><th>Status</th><th></th></tr>
{{range .List}}<tr><td style="white-space:nowrap">{{when .At}}<div class="muted">{{.Actor}}</div></td><td><span class="chip">{{contribkind .Kind}}</span> {{.Title}}</td>
<td>{{if hasprefix .Status "pull request merged"}}<span class="pill ok">PR{{with .PR}} #{{.}}{{end}} merged</span>{{else if hasprefix .Status "pull request closed"}}<span class="pill">PR{{with .PR}} #{{.}}{{end}} closed without merging</span>{{else if hasprefix .Status "pull request open"}}<span class="pill wait">PR{{with .PR}} #{{.}}{{end}} open</span>{{else if hasprefix .Status "pull request started"}}<span class="pill open">Proposed on GitHub</span>{{else if hasprefix .Status "saved"}}<span class="pill">Saved as a file</span>{{else}}<span class="pill">{{.Status}}</span>{{end}}</td>
<td style="text-align:right">{{if .URL}}<a class="btn secondary compact" href="{{.URL}}" target="_blank" rel="noopener">{{if hasprefix .Status "pull request started"}}Create PR ↗{{else}}Open{{with .PR}} PR #{{.}}{{end}} on GitHub ↗{{end}}</a>{{else if hassuffix .Target ".tar.gz"}}<a class="btn secondary compact" href="/contributions/{{.ID}}/download">Download</a>{{else}}<span class="muted code">{{.Target}}</span>{{end}}</td></tr>
{{else}}<tr><td colspan="4" class="muted">None yet.</td></tr>{{end}}</table></div>
{{template "pager" .ListPager}}
</main></body></html>{{end}}

{{define "newcontribution"}}` + head + `<title>New contribution</title>{{template "style"}}</head><body><main class="wide">
{{template "nav" "contributions"}}<p><a href="/contributions">← Contributions</a></p><h1>Review what will be sent</h1>
{{with .Error}}<div class="banner bad">{{.}}</div>{{end}}{{with .Problem}}<div class="banner bad">{{.}}</div>{{end}}
{{with .Draft}}<form method="post" action="/api/contributions"><input type="hidden" name="format" value="html"><input type="hidden" name="source" value="{{.Source}}"><input type="hidden" name="kind" value="{{.Kind}}">
<div class="banner">Replace anything from your own code with neutral examples before sending.</div>
<label>Title<input type="text" name="title" value="{{.Title}}"></label>
<label>Description<textarea name="body" rows="6" style="width:100%">{{.Body}}</textarea></label>
{{range $.Files}}<label>{{.Path}}<textarea name="file.{{.Path}}" rows="10" style="width:100%;font:12px/1.5 ui-monospace,Menlo,monospace">{{.Content}}</textarea></label>{{end}}
<details><summary class="muted">Other ways to send</summary><label>Send to<input type="text" name="target" value="{{.Target}}"><span class="muted">a private rules repository you have a token for (owner/name), or "bundle" to save a file you send yourself</span></label></details>
<label>Credit (name shown as contributor)<input type="text" name="credit" value="{{.Credit}}"></label>
<label>Sign-off (Name &lt;email&gt;)<input type="text" name="signoff" value="{{.SignOff}}" required></label>
<label style="display:flex;gap:8px;align-items:center;color:var(--fg)"><input type="checkbox" name="dco" value="1" required> I certify the Developer Certificate of Origin (developercertificate.org) for this contribution.</label>

<div class="chips">{{with $.GitHubRepo}}<button type="submit" name="how" value="github" data-propose>Open a pull request on GitHub ↗</button>{{end}}<button type="submit" class="secondary" name="how" value="send">Save or send as above</button></div>
{{with $.GitHubRepo}}<div class="muted" style="margin-top:6px">Opens a proposal for <strong>{{.}}</strong> on GitHub. Press <strong>Propose new file</strong>, then <strong>Create pull request</strong>.</div>{{end}}</form>{{end}}
</main></body></html>{{end}}`))

// collectorSnippet is the exporter to add to an OpenTelemetry Collector,
// with the safe settings that keep a stopped or slow engine from backing up
// the pipeline.
func collectorSnippet(host string, o *OTLPInfo) string {
	ep := host + ":" + o.GRPCPort
	exporter := "otlp/" + brand.ProductName
	if o.GRPCPort == "" {
		ep, exporter = "http://"+host+":"+o.HTTPPort, "otlphttp/"+brand.ProductName
	}
	auth := ""
	if o.TokenRequired {
		auth = "\n    headers: { authorization: \"Bearer ${env:" + brand.Env("INGEST_TOKEN") + "}\" }"
	}
	return `exporters:
  ` + exporter + `:
    endpoint: ` + ep + `
    tls: { insecure: true }` + auth + `
    compression: gzip
    timeout: 2s
    sending_queue: { enabled: true, num_consumers: 2, queue_size: 100 }
    retry_on_failure: { enabled: true, initial_interval: 1s, max_interval: 2s, max_elapsed_time: 5s }
service:
  pipelines:   # add it next to the exporters you already have
    traces:  { exporters: [your-backend, ` + exporter + `] }
    metrics: { exporters: [your-backend, ` + exporter + `] }
    logs:    { exporters: [your-backend, ` + exporter + `] }`
}
