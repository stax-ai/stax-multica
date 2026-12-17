package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/linearagent"
	"github.com/multica-ai/multica/server/internal/realtime"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// handoffAfterCancel cancels the run's dispatch, then sends the given issue
// update (which hands the issue to a new agent) through the real HTTP
// handler, wired to the fixture's bus so the autopilot listeners and the
// Linear relay see its events in the server's order. It returns the new
// agent's ID.
func handoffAfterCancel(t *testing.T, f linkedIssueAutopilotFixture, poster *recordingPoster, waitCancelAnswer bool, update map[string]any) string {
	t.Helper()
	ctx := context.Background()
	root, err := f.queries.GetAgentTask(ctx, f.taskID)
	if err != nil {
		t.Fatal(err)
	}
	next := dbfx.New(testPool, testWorkspaceID, testUserID).Agent(t, "Next step "+util.UUIDToString(f.run.ID)[:8], util.UUIDToString(root.RuntimeID))
	update["assignee_type"] = "agent"
	update["assignee_id"] = next
	router, _ := NewRouterWithOptions(testPool, realtime.NewHub(), f.autopilotSvc.Bus, analytics.NoopClient{}, nil, RouterOptions{})
	srv := httptest.NewServer(router)
	defer srv.Close()

	if _, err := f.taskSvc.CancelTask(ctx, f.taskID); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	if waitCancelAnswer {
		if got := poster.waitAnswers(t, 1); len(got) != 1 || !strings.Contains(got[0], "was cancelled in Multica") {
			t.Fatalf("expected the cancellation answer, got %q", got)
		}
	}
	body, _ := json.Marshal(update)
	req, err := http.NewRequest(http.MethodPut, srv.URL+"/api/issues/"+util.UUIDToString(f.run.IssueID), bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("X-Workspace-ID", testWorkspaceID)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update issue: status %d", resp.StatusCode)
	}
	return next
}

// newestTaskFor returns the newest task of agentID on the run's issue.
func newestTaskFor(t *testing.T, f linkedIssueAutopilotFixture, agentID string) db.AgentTaskQueue {
	t.Helper()
	tasks, err := f.queries.ListTasksByIssue(context.Background(), f.run.IssueID)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		if util.UUIDToString(task.AgentID) == agentID {
			return task
		}
	}
	t.Fatalf("no task for agent %s on the issue", agentID)
	return db.AgentTaskQueue{}
}

// finishWithOutput runs and completes a task, then expects its output as the
// session's last answer and no "Done." answer before it.
func finishWithOutput(t *testing.T, f linkedIssueAutopilotFixture, poster *recordingPoster, taskID string, wantAnswers int) {
	t.Helper()
	id := parseUUID(taskID)
	runTaskWithBudget(t, f.queries, id, 1)
	if _, err := f.taskSvc.CompleteTask(context.Background(), id, []byte(`{"output":"Reviewed after the stop."}`), "", "", "", false, "", ""); err != nil {
		t.Fatalf("CompleteTask: %v", err)
	}
	requireRunStatus(t, f, "completed")
	got := poster.waitAnswers(t, wantAnswers)
	if len(got) != wantAnswers || !strings.HasPrefix(got[len(got)-1], "response: Reviewed after the stop.") {
		t.Fatalf("expected the next agent's output as the last of %d answers, got %q", wantAnswers, got)
	}
	for _, a := range got {
		if strings.HasPrefix(a, "response: Done.") {
			t.Fatalf("session was told %q before the next agent finished", a)
		}
	}
}

// Stop first, then hand the issue to another agent and move it to in_review
// in one update: the in_review move must not settle the run before the new
// agent's run exists; the run follows that run and the session is reopened
// and gets its output.
func TestLinearSessionStopThenHandoffToInReviewFollowsNewAgent(t *testing.T) {
	f := dispatchCreateIssueAutopilot(t, "Linear session stop then handoff")
	poster := linearSessionRun(t, f)

	next := handoffAfterCancel(t, f, poster, true, map[string]any{"status": "in_review"})
	task := newestTaskFor(t, f, next)
	requireRunTask(t, f, task.ID)
	requireRunStatus(t, f, "issue_created")
	poster.waitFor(t, linearagent.ActivityThought, "Picked up again in Multica.")

	finishWithOutput(t, f, poster, util.UUIDToString(task.ID), 2)
}

// The same handoff before the cancellation answer went out: Linear must not
// be told "Done." while the new agent hasn't started.
func TestLinearSessionQuickHandoffAfterStopDoesNotAnswerDone(t *testing.T) {
	f := dispatchCreateIssueAutopilot(t, "Linear session quick handoff")
	const settle = 500 * time.Millisecond
	poster := linearSessionRunSettle(t, f, settle)

	next := handoffAfterCancel(t, f, poster, false, map[string]any{"status": "in_review"})
	task := newestTaskFor(t, f, next)
	requireRunTask(t, f, task.ID)
	requireRunStatus(t, f, "issue_created")
	// Let the cancel settle pass: the relay must see the run moved on and
	// stay quiet.
	time.Sleep(settle + 200*time.Millisecond)
	if got := poster.answers(); len(got) != 0 {
		t.Fatalf("expected no answer before the next agent finished, got %q", got)
	}

	finishWithOutput(t, f, poster, util.UUIDToString(task.ID), 1)
}

// A plain reassign after a stop (no status change) follows the new agent too.
func TestLinearSessionReassignAfterStopFollowsNewAgent(t *testing.T) {
	f := dispatchCreateIssueAutopilot(t, "Linear session reassign after stop")
	poster := linearSessionRun(t, f)

	next := handoffAfterCancel(t, f, poster, true, map[string]any{})
	task := newestTaskFor(t, f, next)
	requireRunTask(t, f, task.ID)
	poster.waitFor(t, linearagent.ActivityThought, "Picked up again in Multica.")

	finishWithOutput(t, f, poster, util.UUIDToString(task.ID), 2)
}

// A handoff that starts no run (suppress_run) after a stop still settles the
// run on in_review, as before, instead of leaving it open.
func TestLinearSessionSuppressedHandoffAfterStopCompletesRun(t *testing.T) {
	f := dispatchCreateIssueAutopilot(t, "Linear session suppressed handoff")
	poster := linearSessionRun(t, f)

	handoffAfterCancel(t, f, poster, true, map[string]any{"status": "in_review", "suppress_run": true})
	requireRunTask(t, f, f.taskID)
	requireRunStatus(t, f, "completed")
	if got := poster.waitAnswers(t, 1); len(got) != 1 {
		t.Fatalf("expected only the cancellation answer, got %q", got)
	}
}
