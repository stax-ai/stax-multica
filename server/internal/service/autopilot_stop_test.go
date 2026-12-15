package service

import (
	"context"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// runDoneRecorder collects autopilot:run_done events.
type runDoneRecorder struct {
	mu     sync.Mutex
	events []map[string]any
}

func recordRunDone(bus *events.Bus) *runDoneRecorder {
	r := &runDoneRecorder{}
	bus.Subscribe(protocol.EventAutopilotRunDone, func(e events.Event) {
		if p, ok := e.Payload.(map[string]any); ok {
			r.mu.Lock()
			r.events = append(r.events, p)
			r.mu.Unlock()
		}
	})
	return r
}

func (r *runDoneRecorder) statuses(runID string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.events {
		if e["run_id"] == runID {
			out = append(out, e["status"].(string))
		}
	}
	return out
}

// stopFixture builds a run_only autopilot with one running run that has no
// task yet.
func stopFixture(t *testing.T) (principalFixture, db.Autopilot, db.AutopilotRun, string) {
	t.Helper()
	fx, owner := newPrincipalFixture(t)
	agentID := fx.privateAgentOwnedBy(t, owner, "stop")
	autopilotID, triggerID := fx.autopilotWithTrigger(t, agentID, owner, owner)
	runID := fx.Insert(t, "autopilot_run", testutil.Cols{
		"autopilot_id": autopilotID,
		"trigger_id":   triggerID,
		"source":       "webhook",
		"status":       "running",
	})
	ctx := context.Background()
	ap, err := fx.q.GetAutopilot(ctx, util.MustParseUUID(autopilotID))
	if err != nil {
		t.Fatal(err)
	}
	run, err := fx.q.GetAutopilotRun(ctx, util.MustParseUUID(runID))
	if err != nil {
		t.Fatal(err)
	}
	return fx, ap, run, agentID
}

// A run that fails at dispatch must announce it: consumers that settle on
// run_done (the Linear agent relay) otherwise never hear about it.
func TestFailRunPublishesRunDone(t *testing.T) {
	fx, ap, run, _ := stopFixture(t)
	rec := recordRunDone(fx.svc.Bus)

	fx.svc.failRun(context.Background(), ap, run.ID, "enqueue failed")

	if got := rec.statuses(util.UUIDToString(run.ID)); len(got) != 1 || got[0] != "failed" {
		t.Fatalf("run_done statuses = %v, want [failed]", got)
	}
}

func TestStopAutopilotRunFailsUndispatchedRun(t *testing.T) {
	fx, _, run, _ := stopFixture(t)
	rec := recordRunDone(fx.svc.Bus)
	ctx := context.Background()

	stopped, err := fx.svc.StopAutopilotRun(ctx, run.ID, "stopped from Linear")
	if err != nil || !stopped {
		t.Fatalf("StopAutopilotRun = %v, %v", stopped, err)
	}
	got, err := fx.q.GetAutopilotRun(ctx, run.ID)
	if err != nil || got.Status != "failed" || got.FailureReason.String != "stopped from Linear" {
		t.Fatalf("run = %q %q err=%v", got.Status, got.FailureReason.String, err)
	}
	if !isAutopilotRunComplete(got) {
		t.Fatal("a stopped run must read as complete so the webhook worker skips it")
	}
	if s := rec.statuses(util.UUIDToString(run.ID)); len(s) != 1 || s[0] != "failed" {
		t.Fatalf("run_done statuses = %v", s)
	}

	// Stopping again finds nothing to stop.
	if stopped, err := fx.svc.StopAutopilotRun(ctx, run.ID, "stopped from Linear"); err != nil || stopped {
		t.Fatalf("second stop = %v, %v", stopped, err)
	}
}

func TestStopAutopilotRunCancelsTask(t *testing.T) {
	fx, _, run, agentID := stopFixture(t)
	ctx := context.Background()
	agent, err := fx.q.GetAgent(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatal(err)
	}
	taskID := fx.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id":         agentID,
		"runtime_id":       util.UUIDToString(agent.RuntimeID),
		"status":           "queued",
		"autopilot_run_id": util.UUIDToString(run.ID),
	})

	stopped, err := fx.svc.StopAutopilotRun(ctx, run.ID, "stopped from Linear")
	if err != nil || !stopped {
		t.Fatalf("StopAutopilotRun = %v, %v", stopped, err)
	}
	task, err := fx.q.GetAgentTask(ctx, util.MustParseUUID(taskID))
	if err != nil || task.Status != "cancelled" {
		t.Fatalf("task status = %q err=%v", task.Status, err)
	}
}

// Deleting a create_issue run's issue fails the run in SQL; it must still be
// announced like every other way a run ends.
func TestFailAutopilotRunsByIssuePublishesRunDone(t *testing.T) {
	fx, _, run, _ := stopFixture(t)
	ctx := context.Background()
	issueID := fx.Issue(t, "run issue")
	fx.Exec(t, `UPDATE autopilot_run SET status = 'issue_created', issue_id = $2 WHERE id = $1`, run.ID, util.MustParseUUID(issueID))
	rec := recordRunDone(fx.svc.Bus)
	if err := fx.svc.FailAutopilotRunsByIssue(ctx, util.MustParseUUID(issueID)); err != nil {
		t.Fatal(err)
	}
	if got := rec.statuses(util.UUIDToString(run.ID)); len(got) != 1 || got[0] != "failed" {
		t.Fatalf("run_done statuses = %v, want [failed]", got)
	}
}
