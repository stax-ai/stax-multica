package linearagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/redact"
)

// sessionCommentWindow is how long after its last activity a Linear session
// keeps receiving agent comments from Multica issues for the same Linear key.
const sessionCommentWindow = 14 * 24 * time.Hour

// maxCommentBody keeps a relayed comment to a readable size.
const maxCommentBody = 4000

// issueKeyTitle matches Multica issues titled after a Linear issue, in the
// "<KEY>: <title>" form (for example "ENG-123: Fix the export").
var issueKeyTitle = regexp.MustCompile(`^\s*([A-Z][A-Z0-9]*-\d+)\s*:`)

// IssueKeyFromTitle returns the Linear key a Multica issue title starts with.
func IssueKeyFromTitle(title string) string {
	m := issueKeyTitle.FindStringSubmatch(title)
	if m == nil {
		return ""
	}
	return m[1]
}

// Poster posts activities into a Linear agent session. *Client implements it.
type Poster interface {
	CreateActivity(ctx context.Context, sessionID, kind, body string, ephemeral bool) error
}

// Relay posts what Multica's agents do back into the Linear sessions that
// started it: each run's final answer (or failure), and the comments agents
// write on the Multica issue for the same Linear key, whichever workspace it
// is in. That second part is what carries a session across the hand-off from
// the triage workspace to an engineer's workspace.
type Relay struct {
	Queries *db.Queries
	Poster  Poster
	// Enabled is checked on every event (the feature flag can change at runtime).
	Enabled func(ctx context.Context) bool
	Now     func() time.Time
	// AppURL is the Multica web app's base URL, for links back to issues.
	AppURL string
	// Retry overrides DefaultRetry for final answers (zero uses the default).
	Retry Retry
	// CancelSettle is how long OnTaskCancelled waits before deciding a
	// cancellation ended the run (zero uses DefaultCancelSettle): a rerun
	// cancels the queued task before it enqueues the replacement.
	CancelSettle time.Duration
	// WorkspaceAllowed limits which workspaces' agent comments are mirrored
	// (nil allows all). It is the same allowlist that routes sessions.
	WorkspaceAllowed func(slug string) bool
}

func (r *Relay) active(ctx context.Context) bool {
	if r == nil || r.Queries == nil || r.Poster == nil {
		return false
	}
	if p, ok := r.Poster.(*Client); ok && p == nil {
		return false
	}
	return r.Enabled == nil || r.Enabled(ctx)
}

func (r *Relay) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Run outcomes the relay reacts to (the status of autopilot:run_done).
const (
	RunCompleted = "completed"
	RunFailed    = "failed"
	RunSkipped   = "skipped"
)

// Retry bounds the retries of a final answer: a run's outcome is posted
// once, so a transient Linear error must not lose it.
type Retry struct {
	Attempts int
	Backoff  time.Duration // tripled after each attempt
}

// DefaultCancelSettle is the default for Relay.CancelSettle.
const DefaultCancelSettle = 5 * time.Second

// DefaultRetry tries four times over about 13 seconds.
var DefaultRetry = Retry{Attempts: 4, Backoff: time.Second}

// OnRunDone posts a settled autopilot run's outcome to the Linear session
// whose webhook delivery started it. It covers every way a run ends: a
// run_only task finishing, a create_issue run settling from its issue's task,
// and runs skipped or failed before any task existed.
func (r *Relay) OnRunDone(ctx context.Context, runID, status string) {
	if !r.active(ctx) {
		return
	}
	id, err := util.ParseUUID(runID)
	if err != nil {
		return
	}
	run, err := r.Queries.GetAutopilotRun(ctx, id)
	if err != nil || !run.WebhookDeliveryID.Valid {
		return
	}
	if status == "" {
		status = run.Status
	}
	switch status {
	case RunCompleted, RunFailed, RunSkipped:
	default:
		return
	}
	sd, err := r.Queries.ClaimLinearAgentSessionDeliveryResponse(ctx, run.WebhookDeliveryID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("linear agent relay: claim response failed", "run_id", runID, "error", err)
		}
		return
	}
	kind, body := r.runOutcome(ctx, run, status)
	r.postClaimed(ctx, run.WebhookDeliveryID, sd.LinearSessionID, kind, body)
}

// postClaimed posts a claimed delivery's answer. If it can't be posted, the
// claim is released so a later event can still deliver it.
func (r *Relay) postClaimed(ctx context.Context, deliveryID pgtype.UUID, sessionID, kind, body string) {
	retry := r.Retry
	if retry.Attempts <= 0 {
		retry = DefaultRetry
	}
	if err := PostWithRetry(ctx, r.Poster, retry, sessionID, kind, body); err != nil {
		if rerr := r.Queries.ReleaseLinearAgentSessionDeliveryResponse(ctx, deliveryID); rerr != nil {
			slog.Warn("linear agent relay: release claim failed", "linear_session_id", sessionID, "error", rerr)
		}
	}
}

// runOutcome builds the activity that answers a session for a settled run.
func (r *Relay) runOutcome(ctx context.Context, run db.AutopilotRun, status string) (kind, body string) {
	title := "The Multica run"
	if ap, err := r.Queries.GetAutopilot(ctx, run.AutopilotID); err == nil && ap.Title != "" {
		title = ap.Title
	}
	// The task that decided the run: for create_issue, the newest attempt of
	// its dispatch chain (a retry can succeed after the first task failed).
	var task *db.AgentTaskQueue
	if chain := r.dispatchChain(ctx, run); len(chain) > 0 {
		task = &chain[len(chain)-1]
		for i := len(chain) - 1; i >= 0; i-- {
			if chain[i].Status == "completed" {
				task = &chain[i]
				break
			}
		}
	} else if run.TaskID.Valid {
		if t, err := r.Queries.GetAgentTask(ctx, run.TaskID); err == nil {
			task = &t
		}
	}
	reason := ""
	if run.FailureReason.Valid {
		reason = strings.TrimSpace(run.FailureReason.String)
	}
	switch status {
	case RunCompleted:
		out := TaskOutput(run.Result)
		if out == "" && task != nil {
			out = TaskOutput(task.Result)
		}
		if out == "" {
			out = "Done."
		}
		body = redact.Text(out)
		if ref := r.issueRef(ctx, run.IssueID); ref != "" {
			body += "\n\nMultica issue: " + ref
		}
		return ActivityResponse, body
	case RunSkipped:
		body = title + " did not start."
		if reason != "" {
			body = title + " did not start: " + Truncate(redact.Text(reason), 1500)
		}
		return ActivityError, body
	default:
		if task != nil && task.Status == "cancelled" {
			return ActivityResponse, title + " was cancelled in Multica."
		}
		body = title + " failed."
		if reason != "" {
			body += "\n\n" + Truncate(redact.Text(reason), 1500)
		}
		return ActivityError, body
	}
}

// dispatchChain returns a create_issue run's dispatch attempts, oldest
// first: its root task (recorded on the run, or else the issue creator's
// oldest non-retry task) and the retries that descend from it. Tasks other
// agents ran on the issue (mentions, replies) are not part of it. It mirrors
// AutopilotService.loadDispatchChain without persisting anything.
func (r *Relay) dispatchChain(ctx context.Context, run db.AutopilotRun) []db.AgentTaskQueue {
	if !run.IssueID.Valid {
		return nil
	}
	tasks, err := r.Queries.ListTasksByIssue(ctx, run.IssueID) // newest first
	if err != nil {
		return nil
	}
	root := run.TaskID
	if !root.Valid {
		issue, err := r.Queries.GetIssue(ctx, run.IssueID)
		if err != nil || issue.CreatorType != "agent" {
			return nil
		}
		for _, t := range tasks {
			if !t.RetryOfTaskID.Valid && t.AgentID == issue.CreatorID {
				root = t.ID
			}
		}
		if !root.Valid {
			return nil
		}
	}
	in := map[pgtype.UUID]bool{}
	var chain []db.AgentTaskQueue
	for i := len(tasks) - 1; i >= 0; i-- {
		t := tasks[i]
		if t.ID != root && !(t.RetryOfTaskID.Valid && in[t.RetryOfTaskID]) {
			continue
		}
		in[t.ID] = true
		chain = append(chain, t)
	}
	return chain
}

// OnTaskCancelled answers the session of a create_issue run whose dispatch
// was cancelled in Multica. Such a run stays open (its issue may still be
// picked up), so no run_done fires; once no attempt is left running, the
// session is told it was cancelled. run_only cancellations settle the run
// and arrive through OnRunDone.
func (r *Relay) OnTaskCancelled(ctx context.Context, taskID string) {
	if !r.active(ctx) {
		return
	}
	id, err := util.ParseUUID(taskID)
	if err != nil {
		return
	}
	task, err := r.Queries.GetAgentTask(ctx, id)
	if err != nil || task.AutopilotRunID.Valid || !task.IssueID.Valid {
		return
	}
	run, err := r.Queries.GetAutopilotRunByIssue(ctx, task.IssueID)
	if err != nil || !run.WebhookDeliveryID.Valid {
		return
	}
	chain := r.dispatchChain(ctx, run)
	found := false
	for _, t := range chain {
		if t.ID == task.ID {
			found = true
		}
		switch t.Status {
		case "completed", "failed", "cancelled":
		default:
			return // another attempt is still running
		}
	}
	if !found {
		return
	}
	// A cancellation is also how a queued task is replaced (reassigned to
	// another agent, or rerun); a rerun enqueues its replacement just after
	// the cancel. Wait, then answer only if this is still the run's dispatch.
	wait := r.CancelSettle
	if wait <= 0 {
		wait = DefaultCancelSettle
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(wait):
	}
	// A replacement takes over the run's dispatch (autopilot_run.task_id), so
	// look again: the cancelled task must still be in the open run's chain,
	// with no attempt left running.
	current, err := r.Queries.GetAutopilotRunByIssue(ctx, task.IssueID)
	if err != nil || current.ID != run.ID {
		return
	}
	found = false
	for _, t := range r.dispatchChain(ctx, current) {
		if t.ID == task.ID {
			found = true
		}
		switch t.Status {
		case "completed", "failed", "cancelled":
		default:
			return
		}
	}
	if !found {
		return
	}
	sd, err := r.Queries.ClaimLinearAgentSessionDeliveryResponse(ctx, run.WebhookDeliveryID)
	if err != nil {
		return
	}
	// A rerun or handoff can take over the run between the check above and
	// the claim, and OnRunResumed would then find nothing to reopen. Look
	// once more and give the claim back if the run has moved on.
	if latest, err := r.Queries.GetAutopilotRunByIssue(ctx, task.IssueID); err != nil || latest.ID != run.ID || latest.TaskID != current.TaskID {
		if rerr := r.Queries.ReleaseLinearAgentSessionDeliveryResponse(ctx, run.WebhookDeliveryID); rerr != nil {
			slog.Warn("linear agent relay: release claim failed", "linear_session_id", sd.LinearSessionID, "error", rerr)
		}
		return
	}
	title := "The Multica run"
	if ap, err := r.Queries.GetAutopilot(ctx, run.AutopilotID); err == nil && ap.Title != "" {
		title = ap.Title
	}
	body := title + " was cancelled in Multica."
	if ref := r.issueRef(ctx, run.IssueID); ref != "" {
		body += "\n\nMultica issue: " + ref
	}
	r.postClaimed(ctx, run.WebhookDeliveryID, sd.LinearSessionID, ActivityResponse, body)
}

// OnRunResumed reopens a session that was told its run was cancelled, once
// the run follows new work again: a rerun of the cancelled dispatch, or a
// workflow handoff to the next assignee. The claim on the answer is
// released so the run's real outcome is posted when it settles.
func (r *Relay) OnRunResumed(ctx context.Context, runID string) {
	if !r.active(ctx) {
		return
	}
	id, err := util.ParseUUID(runID)
	if err != nil {
		return
	}
	run, err := r.Queries.GetAutopilotRun(ctx, id)
	if err != nil || !run.WebhookDeliveryID.Valid {
		return
	}
	// If OnTaskCancelled holds the claim but hasn't posted yet, RespondedAt
	// is already set here, so this reopens it; if it claims after this
	// check, it sees the moved dispatch and gives the claim back.
	sd, err := r.Queries.GetLinearAgentSessionDelivery(ctx, run.WebhookDeliveryID)
	if err != nil || !sd.RespondedAt.Valid {
		return // never answered: the outcome will answer it
	}
	if err := r.Queries.ReleaseLinearAgentSessionDeliveryResponse(ctx, run.WebhookDeliveryID); err != nil {
		slog.Warn("linear agent relay: reopen session failed", "run_id", runID, "error", err)
		return
	}
	body := "Picked up again in Multica."
	if ref := r.issueRef(ctx, run.IssueID); ref != "" {
		body += "\n\nMultica issue: " + ref
	}
	if err := r.Poster.CreateActivity(ctx, sd.LinearSessionID, ActivityThought, body, false); err != nil {
		slog.Warn("linear agent relay: post resumed thought failed", "run_id", runID, "error", err)
	}
}

// issueRef names a Multica issue as "KEY-12: title", linked when the app
// URL is known.
func (r *Relay) issueRef(ctx context.Context, issueID pgtype.UUID) string {
	if !issueID.Valid {
		return ""
	}
	issue, err := r.Queries.GetIssue(ctx, issueID)
	if err != nil {
		return ""
	}
	ws, err := r.Queries.GetWorkspace(ctx, issue.WorkspaceID)
	if err != nil {
		return issue.Title
	}
	key := fmt.Sprintf("%s-%d", ws.IssuePrefix, issue.Number)
	if r.AppURL != "" {
		return fmt.Sprintf("[%s](%s/%s/issues/%s): %s", key, strings.TrimRight(r.AppURL, "/"), ws.Slug, key, issue.Title)
	}
	return key + ": " + issue.Title
}

// PostWithRetry posts a non-ephemeral activity, retrying with backoff. It is
// for answers that are posted exactly once and would otherwise be lost.
func PostWithRetry(ctx context.Context, p Poster, retry Retry, sessionID, kind, body string) error {
	var err error
	wait := retry.Backoff
	for attempt := 1; attempt <= retry.Attempts; attempt++ {
		if err = p.CreateActivity(ctx, sessionID, kind, body, false); err == nil {
			return nil
		}
		if attempt == retry.Attempts {
			break
		}
		select {
		case <-ctx.Done():
			attempt = retry.Attempts
		case <-time.After(wait):
			wait *= 3
		}
	}
	slog.Warn("linear agent relay: post answer failed", "linear_session_id", sessionID, "kind", kind, "error", err)
	return err
}

// TaskOutput reads the agent's final message from a task result.
func TaskOutput(result []byte) string {
	if len(result) == 0 {
		return ""
	}
	var r struct {
		Output  string `json:"output"`
		Comment string `json:"comment"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return ""
	}
	if s := strings.TrimSpace(r.Output); s != "" {
		return s
	}
	return strings.TrimSpace(r.Comment)
}

// OnAgentComment mirrors an agent's comment on a "<KEY>: …" Multica issue
// into the recent Linear sessions on that key.
func (r *Relay) OnAgentComment(ctx context.Context, issueID, authorID, content string) {
	if !r.active(ctx) || strings.TrimSpace(content) == "" {
		return
	}
	iid, err := util.ParseUUID(issueID)
	if err != nil {
		return
	}
	issue, err := r.Queries.GetIssue(ctx, iid)
	if err != nil {
		return
	}
	key := IssueKeyFromTitle(issue.Title)
	if key == "" {
		return
	}
	ws, err := r.Queries.GetWorkspace(ctx, issue.WorkspaceID)
	if err != nil {
		return
	}
	// The same allowlist that routes sessions decides whose comments leave.
	if r.WorkspaceAllowed != nil && !r.WorkspaceAllowed(ws.Slug) {
		return
	}
	// Comments in a private project are for its members only.
	if issue.ProjectID.Valid {
		project, err := r.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: issue.ProjectID, WorkspaceID: issue.WorkspaceID})
		if err != nil || project.Visibility == "private" {
			return
		}
	}
	sessions, err := r.Queries.ListRecentLinearAgentSessionsByIssue(ctx, db.ListRecentLinearAgentSessionsByIssueParams{
		LinearIssueIdentifier: key,
		UpdatedAt:             pgtype.Timestamptz{Time: r.now().Add(-sessionCommentWindow), Valid: true},
	})
	if err != nil || len(sessions) == 0 {
		return
	}
	who := "An agent"
	if aid, err := util.ParseUUID(authorID); err == nil {
		if agent, err := r.Queries.GetAgent(ctx, aid); err == nil && agent.Name != "" {
			who = agent.Name
		}
	}
	if ws.Name != "" {
		who = fmt.Sprintf("%s (%s)", who, ws.Name)
	}
	body := fmt.Sprintf("%s commented on %s:\n\n%s", who, key, Truncate(redact.Text(content), maxCommentBody))
	for _, s := range sessions {
		// After a session's final answer, a thought would make Linear show it
		// as working again with nothing left to close it; post a response.
		kind := ActivityThought
		if r.sessionAnswered(ctx, s.LinearSessionID) {
			kind = ActivityResponse
		}
		if err := r.Poster.CreateActivity(ctx, s.LinearSessionID, kind, body, false); err != nil {
			slog.Warn("linear agent relay: post comment failed", "linear_session_id", s.LinearSessionID, "error", err)
			continue
		}
		// Activity keeps the session in the mirroring window.
		if err := r.Queries.TouchLinearAgentSession(ctx, s.LinearSessionID); err != nil {
			slog.Warn("linear agent relay: touch session failed", "linear_session_id", s.LinearSessionID, "error", err)
		}
	}
}

// sessionAnswered reports whether every delivery of a session has its final
// answer (a session with no deliveries counts as answered).
func (r *Relay) sessionAnswered(ctx context.Context, sessionID string) bool {
	deliveries, err := r.Queries.ListLinearAgentSessionDeliveries(ctx, sessionID)
	if err != nil {
		return false
	}
	for _, d := range deliveries {
		if !d.RespondedAt.Valid {
			return false
		}
	}
	return true
}
