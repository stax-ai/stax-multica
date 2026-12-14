package handler

import (
	"log/slog"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/featureflags"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The factory floor is a read-only picture of the workspace's agents: which
// issue each one holds right now, which issues are blocked on a person, and
// how many issues agents finished in the last week.

// RequireFactoryFloor answers 404 while the factory_floor flag is off.
func (h *Handler) RequireFactoryFloor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !featureflags.FactoryFloorEnabled(r.Context(), h.FeatureFlags) {
			writeError(w, http.StatusNotFound, "factory floor is disabled")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type FactoryIssue struct {
	ID         string `json:"id"`
	Identifier string `json:"identifier"`
	Number     int32  `json:"number"`
	Title      string `json:"title"`
	Status     string `json:"status"`
}

type FactoryAgent struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	AvatarURL *string `json:"avatar_url"`
	Status    string  `json:"status"`
}

// FactoryTask is one open run. State is "working" once a runtime has it and
// "waiting" while it is queued.
type FactoryTask struct {
	ID      string       `json:"id"`
	AgentID string       `json:"agent_id"`
	State   string       `json:"state"`
	Since   string       `json:"since"`
	Issue   FactoryIssue `json:"issue"`
}

type FactoryActor struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// FactoryBlocked is a blocked issue with its latest comment, which is
// usually the question the agent stopped on.
type FactoryBlocked struct {
	Issue    FactoryIssue  `json:"issue"`
	Since    string        `json:"since"`
	Assignee *FactoryActor `json:"assignee"`
	AskedBy  *FactoryActor `json:"asked_by"`
	Question string        `json:"question"`
}

type FactoryResponse struct {
	Agents      []FactoryAgent   `json:"agents"`
	Tasks       []FactoryTask    `json:"tasks"`
	Blocked     []FactoryBlocked `json:"blocked"`
	Shipped7d   int32            `json:"shipped_7d"`
	GeneratedAt string           `json:"generated_at"`
}

const factoryQuestionMax = 1200

func factoryTaskState(status string) string {
	switch status {
	case "dispatched", "running", "waiting_local_directory":
		return "working"
	default:
		return "waiting"
	}
}

func clipRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max]) + "…"
}

func factoryActor(kind pgtype.Text, id pgtype.UUID) *FactoryActor {
	if !kind.Valid || !id.Valid {
		return nil
	}
	return &FactoryActor{Type: kind.String, ID: uuidToString(id)}
}

// GetFactory answers GET /api/factory.
func (h *Handler) GetFactory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	wsID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, wsID, "workspace_id")
	if !ok {
		return
	}
	hidden, ok := h.requestHiddenProjects(w, r, wsID)
	if !ok {
		return
	}
	fail := func(step string, err error) {
		if writeQueryCancellation(w, r, err) {
			return
		}
		slog.Warn("factory floor failed", "step", step, "err", err.Error())
		writeError(w, http.StatusInternalServerError, "failed to load the factory floor")
	}

	ws, err := h.Queries.GetWorkspace(ctx, wsUUID)
	if err != nil {
		fail("workspace", err)
		return
	}
	prefix := issuePrefixForWorkspace(ws)
	issueOf := func(id pgtype.UUID, number int32, title, status string) FactoryIssue {
		return FactoryIssue{ID: uuidToString(id), Identifier: prefix + "-" + strconv.Itoa(int(number)), Number: number, Title: title, Status: status}
	}

	agents, err := h.Queries.ListAgents(ctx, wsUUID)
	if err != nil {
		fail("agents", err)
		return
	}
	out := FactoryResponse{
		Agents:      make([]FactoryAgent, 0, len(agents)),
		Tasks:       []FactoryTask{},
		Blocked:     []FactoryBlocked{},
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
	}
	for _, a := range agents {
		out.Agents = append(out.Agents, FactoryAgent{ID: uuidToString(a.ID), Name: a.Name, AvatarURL: textToPtr(a.AvatarUrl), Status: a.Status})
	}

	tasks, err := h.Queries.ListFactoryActiveTasks(ctx, db.ListFactoryActiveTasksParams{WorkspaceID: wsUUID, HiddenProjectIds: hidden.Param()})
	if err != nil {
		fail("tasks", err)
		return
	}
	for _, t := range tasks {
		since := t.CreatedAt
		if t.StartedAt.Valid {
			since = t.StartedAt
		}
		out.Tasks = append(out.Tasks, FactoryTask{
			ID:      uuidToString(t.ID),
			AgentID: uuidToString(t.AgentID),
			State:   factoryTaskState(t.Status),
			Since:   timestampToString(since),
			Issue:   issueOf(t.IssueID, t.IssueNumber, t.IssueTitle, t.IssueStatus),
		})
	}

	blocked, err := h.Queries.ListFactoryBlockedIssues(ctx, db.ListFactoryBlockedIssuesParams{WorkspaceID: wsUUID, HiddenProjectIds: hidden.Param()})
	if err != nil {
		fail("blocked", err)
		return
	}
	for _, b := range blocked {
		item := FactoryBlocked{
			Issue:    issueOf(b.ID, b.Number, b.Title, "blocked"),
			Since:    timestampToString(b.UpdatedAt),
			Assignee: factoryActor(b.AssigneeType, b.AssigneeID),
			Question: clipRunes(b.CommentContent, factoryQuestionMax),
		}
		if b.CommentAuthorType != "" {
			item.AskedBy = factoryActor(pgtype.Text{String: b.CommentAuthorType, Valid: true}, b.CommentAuthorID)
		}
		out.Blocked = append(out.Blocked, item)
	}

	shipped, err := h.Queries.CountFactoryShippedIssues(ctx, db.CountFactoryShippedIssuesParams{
		WorkspaceID:      wsUUID,
		Since:            pgtype.Timestamptz{Time: time.Now().Add(-7 * 24 * time.Hour), Valid: true},
		HiddenProjectIds: hidden.Param(),
	})
	if err != nil {
		fail("shipped", err)
		return
	}
	out.Shipped7d = shipped

	writeJSON(w, http.StatusOK, out)
}
