package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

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
