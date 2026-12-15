package service

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Archiving an agent emits task:cancelled for its autopilot work (stax fork):
// a run_only task, and an issue task while its issue's create_issue run is
// open, so those runs settle. A plain issue task still emits nothing.
func TestCancelTasksForArchivedAgentPublishesAutopilotCancellations(t *testing.T) {
	ctx := context.Background()
	fx, agentID, runtimeID := newArchiveCancelFixture(t)

	autopilotID := fx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id": fx.WorkspaceID, "title": "Archive autopilot", "description": "p",
		"assignee_type": "agent", "assignee_id": agentID, "status": "paused",
		"execution_mode": "run_only", "created_by_type": "member", "created_by_id": fx.UserID,
	})
	runOnlyRun := fx.Insert(t, "autopilot_run", testutil.Cols{"autopilot_id": autopilotID, "source": "manual", "status": "running"})
	runOnly := fx.Task(t, agentID, testutil.Cols{"autopilot_run_id": runOnlyRun, "runtime_id": runtimeID, "status": "running"})

	createdIssue := fx.Issue(t, "Created by an autopilot run")
	fx.Insert(t, "autopilot_run", testutil.Cols{"autopilot_id": autopilotID, "source": "manual", "status": "issue_created", "issue_id": createdIssue})
	dispatch := fx.Task(t, agentID, testutil.Cols{"issue_id": createdIssue, "runtime_id": runtimeID, "status": "queued"})

	plain := fx.Task(t, agentID, testutil.Cols{"issue_id": fx.Issue(t, "Plain issue"), "runtime_id": runtimeID, "status": "running"})

	bus := events.New()
	seen := map[string]int{}
	bus.Subscribe(protocol.EventTaskCancelled, func(e events.Event) { seen[e.TaskID]++ })
	svc := NewTaskService(db.New(fx.Pool), fx.Pool, nil, bus)
	cancelled, err := svc.CancelTasksForArchivedAgent(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatalf("cancel archived agent tasks: %v", err)
	}
	if len(cancelled) != 3 {
		t.Fatalf("cancelled rows = %d, want 3", len(cancelled))
	}
	if seen[runOnly] != 1 || seen[dispatch] != 1 || seen[plain] != 0 {
		t.Fatalf("events run_only=%d dispatch=%d plain=%d, want 1, 1, 0", seen[runOnly], seen[dispatch], seen[plain])
	}
}
