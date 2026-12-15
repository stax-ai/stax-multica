package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// StopAutopilotRun stops an unfinished run on request (stax fork; used by
// the Linear agent app's Stop). It cancels every unfinished task the run
// started. A run that has not been dispatched yet is failed instead, so the
// webhook delivery worker treats it as complete and never dispatches it.
//
// stopped reports whether anything was stopped: false means the run had
// already finished (or a create_issue run's issue exists with no task
// running). A dispatch that is in flight while this runs can still enqueue
// its task afterwards; callers that must catch it call again shortly after.
func (s *AutopilotService) StopAutopilotRun(ctx context.Context, runID pgtype.UUID, reason string) (stopped bool, err error) {
	run, err := s.Queries.GetAutopilotRun(ctx, runID)
	if err != nil {
		return false, fmt.Errorf("load run: %w", err)
	}
	tasks, err := s.unfinishedRunTasks(ctx, run)
	if err != nil {
		return false, err
	}
	if len(tasks) > 0 {
		var errs []error
		for _, t := range tasks {
			if _, err := s.TaskSvc.CancelTask(ctx, t.ID); err != nil {
				errs = append(errs, fmt.Errorf("cancel task %s: %w", util.UUIDToString(t.ID), err))
				continue
			}
			stopped = true
		}
		return stopped, errors.Join(errs...)
	}
	if isAutopilotRunComplete(run) {
		return false, nil
	}
	autopilot, err := s.Queries.GetAutopilot(ctx, run.AutopilotID)
	if err != nil {
		return false, fmt.Errorf("load autopilot: %w", err)
	}
	updated, err := s.failAutopilotRun(ctx, autopilotRunFailure{
		ID:            run.ID,
		FailureReason: pgtype.Text{String: reason, Valid: reason != ""},
	})
	if err != nil {
		return false, fmt.Errorf("fail run: %w", err)
	}
	s.captureAutopilotRunFailed(autopilot, updated, updated.Source, reason)
	s.publishRunDone(util.UUIDToString(autopilot.WorkspaceID), updated, "failed")
	return true, nil
}

// unfinishedRunTasks returns the run's tasks that are not terminal: the
// run_only task (linked by autopilot_run_id), or the active attempts of a
// create_issue run's dispatch chain.
func (s *AutopilotService) unfinishedRunTasks(ctx context.Context, run db.AutopilotRun) ([]db.AgentTaskQueue, error) {
	var tasks []db.AgentTaskQueue
	if run.IssueID.Valid {
		chain, err := s.loadDispatchChain(ctx, run)
		if err != nil {
			return nil, fmt.Errorf("load dispatch chain: %w", err)
		}
		tasks = chain.tasks
	} else {
		t, err := s.Queries.GetAutopilotTaskByRun(ctx, run.ID)
		switch {
		case err == nil:
			tasks = []db.AgentTaskQueue{t}
		case !errors.Is(err, pgx.ErrNoRows):
			return nil, fmt.Errorf("load run task: %w", err)
		}
	}
	var out []db.AgentTaskQueue
	for _, t := range tasks {
		switch t.Status {
		case "completed", "failed", "cancelled":
		default:
			out = append(out, t)
		}
	}
	return out, nil
}
