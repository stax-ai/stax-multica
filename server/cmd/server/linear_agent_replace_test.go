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
	return linearSessionRunSettle(t, f, 50*time.Millisecond)
}

// linearSessionRunSettle is linearSessionRun with the relay's cancel settle.
func linearSessionRunSettle(t *testing.T, f linkedIssueAutopilotFixture, settle time.Duration) *recordingPoster {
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
		CancelSettle: settle,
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

func (p *recordingPoster) has(kind, prefix string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, a := range p.acts {
		if a.kind == kind && strings.HasPrefix(a.body, prefix) {
			return true
		}
	}
	return false
}

func (p *recordingPoster) waitFor(t *testing.T, kind, prefix string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !p.has(kind, prefix) {
		if time.Now().After(deadline) {
			t.Fatalf("no %s activity starting %q; got %+v", kind, prefix, p.acts)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Cancelling the dispatch answers "cancelled"; a later rerun of it takes
// over the run, reopens the session, and its output is the next answer.
func TestLinearSessionRerunAfterCancelReopensAndAnswers(t *testing.T) {
	ctx := context.Background()
	f := dispatchCreateIssueAutopilot(t, "Linear session cancel then rerun")
	poster := linearSessionRun(t, f)

	if _, err := f.taskSvc.CancelTask(ctx, f.taskID); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	if got := poster.waitAnswers(t, 1); len(got) != 1 || !strings.Contains(got[0], "was cancelled in Multica") {
		t.Fatalf("expected the cancellation answer, got %q", got)
	}

	task, err := f.taskSvc.RerunIssue(ctx, f.run.IssueID, f.taskID, pgtype.UUID{}, parseUUID(testUserID), false, nil)
	if err != nil {
		t.Fatalf("RerunIssue: %v", err)
	}
	requireRunTask(t, f, task.ID)
	poster.waitFor(t, linearagent.ActivityThought, "Picked up again in Multica.")

	runTaskWithBudget(t, f.queries, task.ID, 1)
	if _, err := f.taskSvc.CompleteTask(ctx, task.ID, []byte(`{"output":"Fixed after the cancel."}`), "", "", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask: %v", err)
	}
	requireRunStatus(t, f, "completed")
	got := poster.waitAnswers(t, 2)
	if len(got) != 2 || !strings.HasPrefix(got[1], "response: Fixed after the cancel.") {
		t.Fatalf("expected the rerun's output after the cancellation, got %q", got)
	}
}

// A rerun naming a task outside the run's chain leaves a cancelled run alone.
func TestLinearSessionRerunOfUnrelatedTaskDoesNotAdopt(t *testing.T) {
	ctx := context.Background()
	f := dispatchCreateIssueAutopilot(t, "Linear session unrelated rerun")
	linearSessionRun(t, f)

	root, err := f.queries.GetAgentTask(ctx, f.taskID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.taskSvc.CancelTask(ctx, f.taskID); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	fixture := dbfx.New(testPool, testWorkspaceID, testUserID)
	unrelated := fixture.Task(t, util.UUIDToString(root.AgentID), dbfx.Cols{
		"issue_id": util.UUIDToString(f.run.IssueID), "runtime_id": util.UUIDToString(root.RuntimeID), "status": "cancelled",
	})
	if _, err := f.taskSvc.RerunIssue(ctx, f.run.IssueID, parseUUID(unrelated), pgtype.UUID{}, parseUUID(testUserID), false, nil); err != nil {
		t.Fatalf("RerunIssue: %v", err)
	}
	requireRunTask(t, f, f.taskID)
}

// A derived rerun ("run the assignee again", no task named) after a cancel
// takes over the run too.
func TestLinearSessionDerivedRerunAfterCancelAdopts(t *testing.T) {
	ctx := context.Background()
	f := dispatchCreateIssueAutopilot(t, "Linear session derived rerun")
	poster := linearSessionRun(t, f)

	if _, err := f.taskSvc.CancelTask(ctx, f.taskID); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	poster.waitAnswers(t, 1)
	task, err := f.taskSvc.RerunIssue(ctx, f.run.IssueID, pgtype.UUID{}, pgtype.UUID{}, parseUUID(testUserID), false, nil)
	if err != nil {
		t.Fatalf("RerunIssue: %v", err)
	}
	requireRunTask(t, f, task.ID)
	poster.waitFor(t, linearagent.ActivityThought, "Picked up again in Multica.")
}

// A workflow handoff stops the previous assignee's dispatch and enqueues the
// next assignee's run separately; the run follows the new run.
func TestLinearSessionHandoffAfterStopFollowsNewAssignee(t *testing.T) {
	ctx := context.Background()
	f := dispatchCreateIssueAutopilot(t, "Linear session handoff")
	poster := linearSessionRun(t, f)

	root, err := f.queries.GetAgentTask(ctx, f.taskID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.taskSvc.CancelTask(ctx, f.taskID); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	fixture := dbfx.New(testPool, testWorkspaceID, testUserID)
	next := fixture.Agent(t, "Handoff target "+util.UUIDToString(f.run.ID)[:8], util.UUIDToString(root.RuntimeID))
	if _, err := testPool.Exec(ctx, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, f.run.IssueID, next); err != nil {
		t.Fatal(err)
	}
	taskID := parseUUID(fixture.Task(t, next, dbfx.Cols{
		"issue_id": util.UUIDToString(f.run.IssueID), "runtime_id": util.UUIDToString(root.RuntimeID), "status": "queued",
	}))
	requireRunTask(t, f, f.taskID)
	issue, err := f.queries.GetIssue(ctx, f.run.IssueID)
	if err != nil {
		t.Fatal(err)
	}
	f.taskSvc.AdoptHandoffDispatch(ctx, issue, []pgtype.UUID{f.taskID})
	requireRunTask(t, f, taskID)

	runTaskWithBudget(t, f.queries, taskID, 1)
	if _, err := f.taskSvc.CompleteTask(ctx, taskID, []byte(`{"output":"Done by the next step."}`), "", "", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask: %v", err)
	}
	requireRunStatus(t, f, "completed")
	got := poster.waitAnswers(t, 2)
	if len(got) == 0 || !strings.HasPrefix(got[len(got)-1], "response: Done by the next step.") {
		t.Fatalf("expected the next assignee's output as the last answer, got %q", got)
	}
}

// Archiving the agent cancels its dispatch; the session is told, instead of
// waiting forever.
func TestLinearSessionArchivedAgentCancelIsReported(t *testing.T) {
	ctx := context.Background()
	f := dispatchCreateIssueAutopilot(t, "Linear session agent archived")
	poster := linearSessionRun(t, f)

	root, err := f.queries.GetAgentTask(ctx, f.taskID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.taskSvc.CancelTasksForArchivedAgent(ctx, root.AgentID); err != nil {
		t.Fatalf("CancelTasksForArchivedAgent: %v", err)
	}
	got := poster.waitAnswers(t, 1)
	if len(got) != 1 || !strings.Contains(got[0], "was cancelled in Multica") {
		t.Fatalf("expected one cancelled answer, got %q", got)
	}
}
