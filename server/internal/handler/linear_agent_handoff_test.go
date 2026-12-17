package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// handoffAutopilotRun sets up an issue that a create_issue autopilot run
// created, its dispatch running for agent A, and a project whose in_review
// step hands the issue to agent B. It returns the issue, agent B, the run and
// agent A's dispatch task.
func handoffAutopilotRun(t *testing.T, name string) (issueID, agentB, runID, dispatchID string) {
	t.Helper()
	seedTestCatalog(t)
	agentA := seededReadyAgentID(t)
	var runtimeID string
	dbfx.QueryRow(t, `SELECT runtime_id::text FROM agent WHERE id = $1`, agentA).Scan(&runtimeID)
	agentB = dbfx.Agent(t, name+" reviewer "+workflowTestSuffix(), runtimeID)
	projectID := createWorkflowTestProject(t, name+" project")
	setColumnHandoff(t, projectID, "in_review", handToAgent(agentB, "Review it.")).Want(http.StatusOK)
	issueID = dbfx.Issue(t, name, testutil.Cols{
		"project_id": projectID, "status": "in_progress", "assignee_type": "agent", "assignee_id": agentA,
	})
	dispatchID = dbfx.Task(t, agentA, testutil.Cols{
		"issue_id": issueID, "runtime_id": runtimeID, "status": "running", "started_at": time.Now(),
	})
	var autopilotID string
	dbfx.QueryRow(t, `INSERT INTO autopilot (workspace_id, title, description, assignee_type, assignee_id, status, execution_mode, created_by_type, created_by_id)
		VALUES ($1, $2, 'p', 'agent', $3, 'paused', 'create_issue', 'member', $4) RETURNING id`,
		testWorkspaceID, name, agentA, testUserID).Scan(&autopilotID)
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM autopilot WHERE id = $1`, autopilotID) })
	dbfx.QueryRow(t, `INSERT INTO autopilot_run (autopilot_id, source, status, issue_id, task_id)
		VALUES ($1, 'manual', 'issue_created', $2, $3) RETURNING id`, autopilotID, issueID, dispatchID).Scan(&runID)
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM autopilot_run WHERE id = $1`, runID) })
	return issueID, agentB, runID, dispatchID
}

func runDispatchTask(t *testing.T, runID string) string {
	t.Helper()
	var taskID string
	dbfx.QueryRow(t, `SELECT task_id::text FROM autopilot_run WHERE id = $1`, runID).Scan(&taskID)
	return taskID
}

// A handoff that stops the previous assignee's dispatch and starts the next
// assignee's run moves the autopilot run onto that run (stax fork).
func TestHandoffMovesAutopilotRunToNewAssigneesRun(t *testing.T) {
	issueID, agentB, runID, dispatchID := handoffAutopilotRun(t, "Linear handoff adopts")

	updateIssueForTest(t, issueID, map[string]any{"status": "in_review", "stop_previous_assignee_runs": true}).Want(http.StatusOK)

	var status string
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id = $1`, dispatchID).Scan(&status)
	if status != "cancelled" {
		t.Fatalf("previous dispatch = %s, want cancelled", status)
	}
	got := runDispatchTask(t, runID)
	var agent string
	dbfx.QueryRow(t, `SELECT agent_id::text FROM agent_task_queue WHERE id = $1`, got).Scan(&agent)
	if got == dispatchID || agent != agentB {
		t.Fatalf("run dispatch = %s (agent %s), want agent %s's new run", got, agent, agentB)
	}
}

// With suppress_run, or when the new assignee already has a pending run the
// handoff only coalesces into (here a mention reply), the handoff starts
// nothing, so the run must not latch onto that unrelated work.
func TestSuppressedHandoffLeavesAutopilotRunAlone(t *testing.T) {
	issueID, agentB, runID, dispatchID := handoffAutopilotRun(t, "Linear handoff suppressed")
	var runtimeID string
	dbfx.QueryRow(t, `SELECT runtime_id::text FROM agent WHERE id = $1`, agentB).Scan(&runtimeID)
	mention := dbfx.Task(t, agentB, testutil.Cols{
		"issue_id": issueID, "runtime_id": runtimeID, "status": "queued",
	})

	updateIssueForTest(t, issueID, map[string]any{
		"status": "in_review", "stop_previous_assignee_runs": true, "suppress_run": true,
	}).Want(http.StatusOK)

	if got := runDispatchTask(t, runID); got != dispatchID {
		t.Fatalf("run dispatch = %s, want it left on %s (not the mention task %s)", got, dispatchID, mention)
	}
}

// The dispatch was stopped before the handoff, and the handoff's stop caught
// only an unrelated run of the previous assignee (a comment reply): the run
// still follows the new assignee's run.
func TestHandoffAfterEarlierStopAdoptsPastUnrelatedStoppedRun(t *testing.T) {
	issueID, agentB, runID, dispatchID := handoffAutopilotRun(t, "Linear handoff unrelated stop")
	var agentA, runtimeID string
	dbfx.QueryRow(t, `SELECT agent_id::text, runtime_id::text FROM agent_task_queue WHERE id = $1`, dispatchID).Scan(&agentA, &runtimeID)
	if _, err := testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'cancelled', completed_at = now() WHERE id = $1`, dispatchID); err != nil {
		t.Fatal(err)
	}
	reply := dbfx.Task(t, agentA, testutil.Cols{
		"issue_id": issueID, "runtime_id": runtimeID, "status": "running", "started_at": time.Now(),
	})

	updateIssueForTest(t, issueID, map[string]any{"status": "in_review", "stop_previous_assignee_runs": true}).Want(http.StatusOK)

	var status string
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id = $1`, reply).Scan(&status)
	if status != "cancelled" {
		t.Fatalf("comment reply = %s, want cancelled by the handoff", status)
	}
	got := runDispatchTask(t, runID)
	var agent string
	dbfx.QueryRow(t, `SELECT agent_id::text FROM agent_task_queue WHERE id = $1`, got).Scan(&agent)
	if got == dispatchID || got == reply || agent != agentB {
		t.Fatalf("run dispatch = %s (agent %s), want agent %s's new run", got, agent, agentB)
	}
}

// The deferred autopilot sync is skipped when the update stopped runs but
// started none, so the stopped dispatch's cancellation answers the session
// instead of a false "Done.".
func TestDeferredAutopilotSyncApplies(t *testing.T) {
	stopped := []pgtype.UUID{{Valid: true}}
	for _, tc := range []struct {
		name     string
		deferred bool
		stopped  []pgtype.UUID
		outcome  *IssueRunOutcome
		want     bool
	}{
		{"not deferred", false, nil, &IssueRunOutcome{Status: DispatchQueued}, false},
		{"queued, nothing stopped", true, nil, &IssueRunOutcome{Status: DispatchQueued}, true},
		{"queued after a stop", true, stopped, &IssueRunOutcome{Status: DispatchQueued}, true},
		{"enqueue failed, nothing stopped", true, nil, &IssueRunOutcome{Status: DispatchBlocked}, true},
		{"enqueue failed after a stop", true, stopped, &IssueRunOutcome{Status: DispatchBlocked}, false},
		{"coalesced after a stop", true, stopped, &IssueRunOutcome{Status: DispatchCoalesced}, false},
		{"no outcome after a stop", true, stopped, nil, false},
	} {
		if got := deferredAutopilotSyncApplies(tc.deferred, tc.stopped, tc.outcome); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
