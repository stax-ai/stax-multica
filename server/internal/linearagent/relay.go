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
)

// sessionCommentWindow is how long after its last event a Linear session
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

// Task outcomes the relay reacts to.
const (
	TaskCompleted = "completed"
	TaskFailed    = "failed"
	TaskCancelled = "cancelled"
)

// OnTaskFinished posts a finished autopilot run's outcome to its session.
// outcome is TaskCompleted, TaskFailed or TaskCancelled.
func (r *Relay) OnTaskFinished(ctx context.Context, taskID, outcome string) {
	if !r.active(ctx) {
		return
	}
	id, err := util.ParseUUID(taskID)
	if err != nil {
		return
	}
	task, err := r.Queries.GetAgentTask(ctx, id)
	if err != nil || !task.AutopilotRunID.Valid {
		return
	}
	// A failed attempt that will be retried is not the run's outcome.
	if outcome == TaskFailed && task.Attempt < task.MaxAttempts {
		return
	}
	sr, err := r.Queries.ClaimLinearAgentSessionRunResponse(ctx, task.AutopilotRunID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("linear agent relay: claim run response failed", "task_id", taskID, "error", err)
		}
		return
	}
	var kind, body string
	switch outcome {
	case TaskCompleted:
		kind, body = ActivityResponse, TaskOutput(task.Result)
		if body == "" {
			body = "Done."
		}
	case TaskFailed:
		kind = ActivityError
		body = "The Multica run failed."
		if task.Error.Valid && strings.TrimSpace(task.Error.String) != "" {
			body += "\n\n" + Truncate(task.Error.String, 1500)
		}
	case TaskCancelled:
		// A Stop from Linear already answered; anything else cancelled it in Multica.
		kind, body = ActivityResponse, "The Multica run was cancelled."
	default:
		return
	}
	if err := r.Poster.CreateActivity(ctx, sr.LinearSessionID, kind, body, false); err != nil {
		slog.Warn("linear agent relay: post outcome failed", "linear_session_id", sr.LinearSessionID, "error", err)
	}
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
	if ws, err := r.Queries.GetWorkspace(ctx, issue.WorkspaceID); err == nil && ws.Name != "" {
		who = fmt.Sprintf("%s (%s)", who, ws.Name)
	}
	body := fmt.Sprintf("%s commented on %s:\n\n%s", who, key, Truncate(content, maxCommentBody))
	for _, s := range sessions {
		if err := r.Poster.CreateActivity(ctx, s.LinearSessionID, ActivityThought, body, false); err != nil {
			slog.Warn("linear agent relay: post comment failed", "linear_session_id", s.LinearSessionID, "error", err)
		}
	}
}
