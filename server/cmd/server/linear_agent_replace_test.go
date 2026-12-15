package main

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/linearagent"
	"github.com/multica-ai/multica/server/internal/service"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// recordingPoster collects the activities the relay posts.
type recordingPoster struct {
	mu   sync.Mutex
	acts []struct{ kind, body string }
}

func (p *recordingPoster) CreateActivity(_ context.Context, _ string, kind, body string, _ bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.acts = append(p.acts, struct{ kind, body string }{kind, body})
	return nil
}

func (p *recordingPoster) answers() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, a := range p.acts {
		if a.kind == linearagent.ActivityResponse || a.kind == linearagent.ActivityError {
			out = append(out, a.kind+": "+a.body)
		}
	}
	return out
}

// waitAnswers waits for n final answers, then a little longer to catch extras.
func (p *recordingPoster) waitAnswers(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(p.answers()) < n && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	return p.answers()
}

// linearSessionRun links a dispatched create_issue run to a Linear session
// and wires the relay to the fixture's bus with the autopilot listeners.
func linearSessionRun(t *testing.T, f linkedIssueAutopilotFixture) *recordingPoster {
	t.Helper()
	ctx := context.Background()
	deliveryID := dbid.NewV7()
	if _, err := testPool.Exec(ctx, `UPDATE autopilot_run SET webhook_delivery_id = $2 WHERE id = $1`, f.run.ID, deliveryID); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO linear_agent_session_delivery (webhook_delivery_id, linear_session_id, workspace_id) VALUES ($1, $2, $3)`,
		deliveryID, "sess-"+util.UUIDToString(f.run.ID), testWorkspaceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM linear_agent_session_delivery WHERE webhook_delivery_id = $1`, deliveryID)
	})
	poster := &recordingPoster{}
	subscribeLinearAgentRelay(f.autopilotSvc.Bus, &linearagent.Relay{
		Queries:      f.queries,
		Poster:       poster,
		Retry:        linearagent.Retry{Attempts: 1},
		CancelSettle: 50 * time.Millisecond,
	})
	return poster
}

func requireRunTask(t *testing.T, f linkedIssueAutopilotFixture, want pgtype.UUID) {
	t.Helper()
	run, err := f.queries.GetAutopilotRun(context.Background(), f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if run.TaskID != want {
		t.Fatalf("run dispatch task = %s, want the replacement %s", util.UUIDToString(run.TaskID), util.UUIDToString(want))
	}
}

func reassignQueuedDispatch(t *testing.T, f linkedIssueAutopilotFixture) pgtype.UUID {
	t.Helper()
	ctx := context.Background()
	root, err := f.queries.GetAgentTask(ctx, f.taskID)
	if err != nil {
		t.Fatal(err)
	}
	fixture := dbfx.New(testPool, testWorkspaceID, testUserID)
	other := fixture.Agent(t, "Reassign target "+util.UUIDToString(f.run.ID)[:8], util.UUIDToString(root.RuntimeID))
	issue, err := f.queries.GetIssue(ctx, f.run.IssueID)
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.taskSvc.ReassignQueuedIssueTask(ctx, issue, f.taskID, parseUUID(other), parseUUID(testUserID),
		service.TaskCancellationActor{Type: "member", ID: parseUUID(testUserID)}, nil)
	if err != nil {
		t.Fatalf("ReassignQueuedIssueTask: %v", err)
	}
	requireRunTask(t, f, res.Task.ID)
	return res.Task.ID
}

// Reassigning the queued dispatch, then the replacement's agent setting
// in_review while it runs: the run waits for the replacement and the session
// gets its output, once, and never a "cancelled" answer.
func TestLinearSessionReassignedDispatchAnswersWithReplacementOutput(t *testing.T) {
	ctx := context.Background()
	f := dispatchCreateIssueAutopilot(t, "Linear session reassign completes")
	poster := linearSessionRun(t, f)
	replacement := reassignQueuedDispatch(t, f)

	runTaskWithBudget(t, f.queries, replacement, 1)
	setLinkedIssueStatus(t, f, "in_review")
	requireRunStatus(t, f, "issue_created")
	if got := poster.answers(); len(got) != 0 {
		t.Fatalf("nothing may be answered while the replacement runs, got %q", got)
	}
	if _, err := f.taskSvc.CompleteTask(ctx, replacement, []byte(`{"output":"Fixed by the reassigned agent."}`), "", "", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask: %v", err)
	}
	requireRunStatus(t, f, "completed")
	got := poster.waitAnswers(t, 1)
	if len(got) != 1 || !strings.HasPrefix(got[0], "response: Fixed by the reassigned agent.") {
		t.Fatalf("expected the replacement's output once, got %q", got)
	}
}

func TestLinearSessionReassignedDispatchFailureIsReported(t *testing.T) {
	ctx := context.Background()
	f := dispatchCreateIssueAutopilot(t, "Linear session reassign fails")
	poster := linearSessionRun(t, f)
	replacement := reassignQueuedDispatch(t, f)

	runTaskWithBudget(t, f.queries, replacement, 1)
	if _, err := f.taskSvc.FailTask(ctx, replacement, "replacement crashed", "", "", "", "agent_error", false, "", ""); err != nil {
		t.Fatalf("FailTask: %v", err)
	}
	requireRunStatus(t, f, "failed")
	got := poster.waitAnswers(t, 1)
	if len(got) != 1 || !strings.HasPrefix(got[0], "error: ") || !strings.Contains(got[0], "replacement crashed") {
		t.Fatalf("expected one failure answer, got %q", got)
	}
}

func TestLinearSessionReassignedDispatchCancelIsReported(t *testing.T) {
	ctx := context.Background()
	f := dispatchCreateIssueAutopilot(t, "Linear session reassign cancelled")
	poster := linearSessionRun(t, f)
	replacement := reassignQueuedDispatch(t, f)

	if _, err := f.taskSvc.CancelTask(ctx, replacement); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	got := poster.waitAnswers(t, 1)
	if len(got) != 1 || !strings.Contains(got[0], "was cancelled in Multica") {
		t.Fatalf("expected one cancelled answer, got %q", got)
	}
}

// A rerun cancels the queued dispatch before it enqueues the replacement.
func TestLinearSessionRerunDispatchAnswersWithReplacementOutput(t *testing.T) {
	ctx := context.Background()
	f := dispatchCreateIssueAutopilot(t, "Linear session rerun completes")
	poster := linearSessionRun(t, f)

	task, err := f.taskSvc.RerunIssue(ctx, f.run.IssueID, pgtype.UUID{}, pgtype.UUID{}, parseUUID(testUserID), false, nil)
	if err != nil {
		t.Fatalf("RerunIssue: %v", err)
	}
	requireRunTask(t, f, task.ID)

	runTaskWithBudget(t, f.queries, task.ID, 1)
	setLinkedIssueStatus(t, f, "in_review")
	requireRunStatus(t, f, "issue_created")
	if _, err := f.taskSvc.CompleteTask(ctx, task.ID, []byte(`{"output":"Fixed on the rerun."}`), "", "", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask: %v", err)
	}
	requireRunStatus(t, f, "completed")
	got := poster.waitAnswers(t, 1)
	if len(got) != 1 || !strings.HasPrefix(got[0], "response: Fixed on the rerun.") {
		t.Fatalf("expected the rerun's output once, got %q", got)
	}
}
