// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/tomosuai/tomosu/engine/appcontract"
	"github.com/tomosuai/tomosu/engine/internal/brand"
)

// FixAllAction is the identifier of the check run's "Fix all" button.
const FixAllAction = appcontract.ActionFixAll

// Command is a request from a pull request comment: "/tomosu fix <finding|all>",
// "/tomosu explain <finding>" or "/tomosu rescan".
type Command struct {
	Name    string // fix, explain or rescan
	Finding string // a finding id, "all" (fix only), or "" (rescan)
}

// ParseCommand reads the first line of a comment. addressed is false when
// the comment is not a command for the app at all; ok is false when it is,
// but is not one the app knows.
func ParseCommand(body string) (cmd Command, addressed, ok bool) {
	line, _, _ := strings.Cut(strings.TrimSpace(body), "\n")
	f := strings.Fields(line)
	if len(f) == 0 || !strings.EqualFold(f[0], "/"+brand.ProductName) {
		return Command{}, false, false
	}
	args := f[1:]
	if len(args) == 0 {
		return Command{}, true, false
	}
	name := strings.ToLower(args[0])
	switch {
	case name == appcontract.CommandRescan && len(args) == 1:
		return Command{Name: name}, true, true
	case (name == appcontract.CommandFix || name == appcontract.CommandExplain) && len(args) == 2:
		id := strings.ToLower(args[1])
		if appcontract.ValidFinding(name, id) {
			return Command{Name: name, Finding: id}, true, true
		}
	}
	return Command{}, true, false
}

func commandUsage() string {
	p := "/" + brand.ProductName
	fix, explain, rescan := p+" "+appcontract.CommandFix, p+" "+appcontract.CommandExplain, p+" "+appcontract.CommandRescan
	return fmt.Sprintf("%s didn't recognise that command. It understands:\n\n"+
		"- `%s <finding>` or `%s %s`: open a pull request with the fix, for you to review\n"+
		"- `%s <finding>`: explain a finding here\n"+
		"- `%s`: scan this pull request again\n\n"+
		"A finding id looks like `f-0123456789ab`; the check run lists them.", brand.DisplayName, fix, fix, appcontract.FindingAll, explain, rescan)
}

func forkReply() string {
	return fmt.Sprintf("Fixes can't be pushed to a fork, so %s won't open one for this pull request. Use `/%s %s <finding>` to see what to change.",
		brand.DisplayName, brand.ProductName, appcontract.CommandExplain)
}

func (s *Server) noWorkflowReply(err error) string {
	docs := "the app's documentation"
	if s.cfg.DocsURL != "" {
		docs = s.cfg.DocsURL
	}
	if errors.Is(err, errWorkflowRefused) {
		return fmt.Sprintf("%s couldn't start `%s`: the workflow on the default branch doesn't accept this command. Update it to the current version; see %s.",
			brand.DisplayName, workflowPath(), docs)
	}
	return fmt.Sprintf("%s couldn't run this: `%s` is not on the default branch. Merge the setup pull request, or add the file by hand; see %s.",
		brand.DisplayName, workflowPath(), docs)
}

type ghSender struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

func (u ghSender) bot() bool { return u.Type == "Bot" || strings.HasSuffix(u.Login, "[bot]") }

type ghEventRepo struct {
	ID            int64     `json:"id"`
	FullName      string    `json:"full_name"`
	DefaultBranch string    `json:"default_branch"`
	Owner         ghAccount `json:"owner"`
}

type ghEventInstallation struct {
	ID int64 `json:"id"`
}

// ownCheckRun reports whether a check run's app is this one.
func (s *Server) ownCheckRun(id int64, clientID string) bool {
	if s.app.ID > 0 {
		return id == s.app.ID
	}
	return s.app.ClientID != "" && clientID == s.app.ClientID
}

// queueCheckRun handles a check run event: the "Fix all" button on a check
// run this app created starts the fix workflow for that pull request.
func (s *Server) queueCheckRun(body []byte) {
	var ev struct {
		Action   string `json:"action"`
		CheckRun struct {
			App struct {
				ID       int64  `json:"id"`
				ClientID string `json:"client_id"`
			} `json:"app"`
			PullRequests []struct {
				Number int `json:"number"`
			} `json:"pull_requests"`
		} `json:"check_run"`
		RequestedAction struct {
			Identifier string `json:"identifier"`
		} `json:"requested_action"`
		Repository   ghEventRepo         `json:"repository"`
		Installation ghEventInstallation `json:"installation"`
		Sender       ghSender            `json:"sender"`
	}
	if json.Unmarshal(body, &ev) != nil || ev.Action != "requested_action" {
		return
	}
	repo := ev.Repository.FullName
	switch {
	case ev.RequestedAction.Identifier != FixAllAction:
		s.logf("check_run %s: ignored: unknown action %q", repo, ev.RequestedAction.Identifier)
		return
	case !s.ownCheckRun(ev.CheckRun.App.ID, ev.CheckRun.App.ClientID):
		s.logf("check_run %s: ignored: another app's check run", repo)
		return
	case ev.Sender.bot():
		s.logf("check_run %s: ignored: requested by a bot", repo)
		pr := 0
		if len(ev.CheckRun.PullRequests) > 0 {
			pr = ev.CheckRun.PullRequests[0].Number
		}
		s.emitCommand(appcontract.EventCommandRefused, ev.Installation.ID, ev.Repository, pr,
			eventDetail{Command: appcontract.CommandFix, EventName: sourceCheckRun, Reason: appcontract.ReasonBot})
		return
	case len(ev.CheckRun.PullRequests) == 0 || ev.CheckRun.PullRequests[0].Number <= 0:
		s.logf("check_run %s: ignored: the check run names no pull request", repo)
		return
	}
	c, err := s.forRepo(ev.Installation.ID, ev.Repository.ID, repo)
	if err != nil {
		s.logf("check_run: ignored: %v", err)
		return
	}
	pr := ev.CheckRun.PullRequests[0].Number
	run := commandRun{where: fmt.Sprintf("%s#%d", repo, pr), pr: pr, branch: ev.Repository.DefaultBranch, login: ev.Sender.Login,
		cmd: Command{Name: appcontract.CommandFix, Finding: appcontract.FindingAll}, source: sourceCheckRun, owner: ev.Repository.Owner}
	s.queue.add("check_run "+run.where, func(ctx context.Context) { s.runCommand(ctx, c, run) })
}

// queueIssueComment handles a comment on a pull request that starts with
// the app's command.
func (s *Server) queueIssueComment(body []byte) {
	var ev struct {
		Action string `json:"action"`
		Issue  struct {
			Number      int             `json:"number"`
			PullRequest json.RawMessage `json:"pull_request"`
		} `json:"issue"`
		Comment struct {
			ID   int64    `json:"id"`
			Body string   `json:"body"`
			User ghSender `json:"user"`
		} `json:"comment"`
		Repository   ghEventRepo         `json:"repository"`
		Installation ghEventInstallation `json:"installation"`
		Sender       ghSender            `json:"sender"`
	}
	if json.Unmarshal(body, &ev) != nil || ev.Action != "created" {
		return
	}
	if len(ev.Issue.PullRequest) == 0 || string(ev.Issue.PullRequest) == "null" || ev.Issue.Number <= 0 {
		return // an issue, not a pull request
	}
	cmd, addressed, ok := ParseCommand(ev.Comment.Body)
	if !addressed {
		return
	}
	repo := ev.Repository.FullName
	where := fmt.Sprintf("%s#%d", repo, ev.Issue.Number)
	if ev.Sender.bot() || ev.Comment.User.bot() {
		s.logf("issue_comment %s: ignored: a bot's comment", where)
		s.emitCommand(appcontract.EventCommandRefused, ev.Installation.ID, ev.Repository, ev.Issue.Number,
			eventDetail{Command: cmd.Name, EventName: sourceIssueComment, Reason: appcontract.ReasonBot})
		return
	}
	c, err := s.forRepo(ev.Installation.ID, ev.Repository.ID, repo)
	if err != nil {
		s.logf("issue_comment: ignored: %v", err)
		return
	}
	if !ok {
		cmd = Command{} // answered with the usage, if the sender may write
	}
	run := commandRun{where: where, pr: ev.Issue.Number, commentID: ev.Comment.ID, branch: ev.Repository.DefaultBranch,
		login: ev.Sender.Login, cmd: cmd, source: sourceIssueComment, owner: ev.Repository.Owner}
	s.queue.add("issue_comment "+where, func(ctx context.Context) { s.runCommand(ctx, c, run) })
}

// commandRun is one button press or comment command for a pull request.
type commandRun struct {
	where     string // owner/name#pr, for the log
	pr        int
	commentID int64  // the command's comment; 0 for a button
	branch    string // the default branch; "" when the event did not name it
	login     string // who asked
	cmd       Command
	source    string    // the webhook event: sourceCheckRun or sourceIssueComment
	owner     ghAccount // the repository's owner, the installation's account
}

// The webhook events a command comes from, as an event's detail names them.
const (
	sourceCheckRun     = "check_run"
	sourceIssueComment = "issue_comment"
)

// emitCommand sends a command's event: where it was asked, never who asked
// or what the comment said.
func (s *Server) emitCommand(name string, inst int64, repo ghEventRepo, pr int, d eventDetail) {
	s.emit(newEvent(name).withInstallationID(inst).withAccount(repo.Owner.ID, repo.Owner.Login, repo.Owner.Type).
		withRepo(repo.ID, repo.FullName).withPR(pr).withDetail(d))
}

// refused sends command.refused for r, for reason.
func (s *Server) refused(c *repoClient, r commandRun, reason string) {
	s.emitCommand(appcontract.EventCommandRefused, c.inst, ghEventRepo{ID: c.repoID, FullName: c.repo, Owner: r.owner}, r.pr,
		eventDetail{Command: r.cmd.Name, EventName: r.source, Reason: reason})
}

// runCommand runs a button press or a comment command: it checks that its
// sender may write to the repository, then starts the workflow. A Command
// with no name is an unknown command, answered with the usage.
func (s *Server) runCommand(ctx context.Context, c *repoClient, r commandRun) {
	where, pr, cmd := r.where, r.pr, r.cmd
	allowed, err := c.canWrite(ctx, r.login)
	if err != nil {
		s.logf("%s: checking access: %v", where, err)
		s.refused(c, r, appcontract.ReasonGitHubError)
		return
	}
	if !allowed {
		s.logf("%s: ignored: the requester has no write access", where)
		s.refused(c, r, appcontract.ReasonNotWriter)
		return
	}
	if cmd.Name == "" {
		if err := c.comment(ctx, pr, commandUsage()); err != nil {
			s.logf("%s: replying with the usage: %v", where, err)
		}
		s.logf("%s: unknown command, answered with the usage", where)
		s.refused(c, r, appcontract.ReasonUnknown)
		return
	}
	if r.commentID > 0 {
		if err := c.react(ctx, r.commentID, "eyes"); err != nil {
			s.logf("%s: reacting: %v", where, err) // not worth stopping for
		}
	}
	if cmd.Name == appcontract.CommandFix && r.commentID > 0 {
		fork, err := c.fromFork(ctx, pr)
		if err != nil {
			s.logf("%s: reading the pull request: %v", where, err)
			s.refused(c, r, appcontract.ReasonGitHubError)
			return
		}
		if fork {
			if err := c.comment(ctx, pr, forkReply()); err != nil {
				s.logf("%s: replying: %v", where, err)
			}
			s.logf("%s: fix refused: the pull request is from a fork", where)
			s.refused(c, r, appcontract.ReasonFork)
			return
		}
	}
	branch, err := c.defaultBranch(ctx, r.branch, "dispatch")
	if err != nil {
		s.logf("%s: %v", where, err)
		s.refused(c, r, appcontract.ReasonGitHubError)
		return
	}
	err = c.dispatch(ctx, branch, map[string]string{
		appcontract.InputCommand: cmd.Name, appcontract.InputPR: strconv.Itoa(pr),
		appcontract.InputFinding: cmd.Finding, appcontract.InputRequestedBy: r.login,
	})
	if errors.Is(err, errNoWorkflow) || errors.Is(err, errWorkflowRefused) {
		s.logf("%s: %s not started: %v", where, cmd.Name, err)
		if errors.Is(err, errWorkflowRefused) {
			s.refused(c, r, appcontract.ReasonWorkflowOutdated)
		} else {
			s.refused(c, r, appcontract.ReasonWorkflowMissing)
		}
		// Once per pull request: every later command would get the same answer.
		key := pullKey{repoID: c.repoID, pr: pr}
		if !s.toldNoWorkflow.first(key) {
			s.logf("%s: already told about the workflow; not replying again", where)
			return
		}
		if err := c.comment(ctx, pr, s.noWorkflowReply(err)); err != nil {
			s.toldNoWorkflow.forget(key)
			s.logf("%s: replying: %v", where, err)
		}
		return
	}
	if err != nil {
		s.logf("%s: starting %s: %v", where, WorkflowFile, err)
		s.refused(c, r, appcontract.ReasonGitHubError)
		return
	}
	s.logf("%s: started %s (%s %s)", where, WorkflowFile, cmd.Name, cmd.Finding)
	at := ghEventRepo{ID: c.repoID, FullName: c.repo, Owner: r.owner}
	if r.source == sourceCheckRun {
		s.emitCommand(appcontract.EventFixAllDispatched, c.inst, at, pr, eventDetail{})
	} else {
		s.emitCommand(appcontract.EventCommandDispatched, c.inst, at, pr, eventDetail{Command: cmd.Name})
	}
}
