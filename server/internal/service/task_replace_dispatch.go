package service

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// adoptReplacementDispatch keeps an open create_issue autopilot run attached
// to its work when a queued dispatch attempt is replaced (stax fork).
//
// A create_issue run follows its dispatch chain: the task recorded in
// autopilot_run.task_id plus the auto-retries descending from it. Reassigning
// a queued task to another agent, or rerunning it, cancels the task and
// enqueues a replacement that is not linked as a retry, so the run would lose
// sight of the work: the replacement's outcome would never settle the run,
// and an early in_review would complete it with nothing running. When the
// replaced task is in the open run's chain, the run is pointed at the
// replacement, which then roots the chain.
func adoptReplacementDispatch(ctx context.Context, q *db.Queries, issueID, replacedID, replacementID pgtype.UUID) error {
	if !issueID.Valid || !replacedID.Valid || !replacementID.Valid || replacedID == replacementID {
		return nil
	}
	run, err := q.GetAutopilotRunByIssue(ctx, issueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !run.TaskID.Valid || run.TaskID == replacementID {
		return nil
	}
	if run.TaskID != replacedID {
		tasks, err := q.ListTasksByIssue(ctx, issueID) // newest first
		if err != nil {
			return err
		}
		if !dispatchChainIDs(run.TaskID, tasks)[replacedID] {
			return nil
		}
	}
	n, err := q.ReplaceAutopilotRunDispatchTask(ctx, db.ReplaceAutopilotRunDispatchTaskParams{
		ID:                run.ID,
		CurrentTaskID:     run.TaskID,
		ReplacementTaskID: replacementID,
	})
	if err != nil || n == 0 {
		return err
	}
	slog.Info("autopilot run follows replacement dispatch task",
		"run_id", util.UUIDToString(run.ID),
		"replaced_task_id", util.UUIDToString(replacedID),
		"task_id", util.UUIDToString(replacementID),
	)
	return nil
}

// dispatchChainIDs returns the IDs in a run's dispatch chain: its dispatch
// task plus the auto-retries descending from it. tasks are the issue's
// tasks, newest first.
func dispatchChainIDs(root pgtype.UUID, tasks []db.AgentTaskQueue) map[pgtype.UUID]bool {
	inChain := map[pgtype.UUID]bool{root: true}
	for i := len(tasks) - 1; i >= 0; i-- {
		if t := tasks[i]; t.RetryOfTaskID.Valid && inChain[t.RetryOfTaskID] {
			inChain[t.ID] = true
		}
	}
	return inChain
}

// adoptAfterCancelledDispatch points an open create_issue autopilot run at
// new work for its issue when the run's dispatch was cancelled first and the
// new task was enqueued afterwards (stax fork): a rerun of the cancelled
// task, or a workflow handoff that stopped the previous assignee's run
// before starting the next one. Without it the run stays on the cancelled
// task and the new task's outcome never settles it.
//
// It adopts only when cancelledID is cancelled, is in the open run's chain,
// and no attempt in that chain is still unfinished. It returns the run that
// adopted the replacement, or an invalid UUID.
func adoptAfterCancelledDispatch(ctx context.Context, q *db.Queries, issueID, cancelledID, replacementID pgtype.UUID) (pgtype.UUID, error) {
	none := pgtype.UUID{}
	if !issueID.Valid || !cancelledID.Valid || !replacementID.Valid || cancelledID == replacementID {
		return none, nil
	}
	cancelled, err := q.GetAgentTask(ctx, cancelledID)
	if errors.Is(err, pgx.ErrNoRows) {
		return none, nil
	}
	if err != nil {
		return none, err
	}
	if cancelled.Status != "cancelled" || cancelled.IssueID != issueID {
		return none, nil
	}
	run, err := q.GetAutopilotRunByIssue(ctx, issueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return none, nil
	}
	if err != nil {
		return none, err
	}
	if !run.TaskID.Valid || run.TaskID == replacementID {
		return none, nil
	}
	tasks, err := q.ListTasksByIssue(ctx, issueID) // newest first
	if err != nil {
		return none, err
	}
	chain := dispatchChainIDs(run.TaskID, tasks)
	if !chain[cancelledID] {
		return none, nil
	}
	for _, t := range tasks {
		if chain[t.ID] && !isTerminalTaskStatus(t.Status) {
			return none, nil
		}
	}
	n, err := q.ReplaceAutopilotRunDispatchTask(ctx, db.ReplaceAutopilotRunDispatchTaskParams{
		ID:                run.ID,
		CurrentTaskID:     run.TaskID,
		ReplacementTaskID: replacementID,
	})
	if err != nil || n == 0 {
		return none, err
	}
	slog.Info("autopilot run follows new task after its dispatch was cancelled",
		"run_id", util.UUIDToString(run.ID),
		"cancelled_task_id", util.UUIDToString(cancelledID),
		"task_id", util.UUIDToString(replacementID),
	)
	return run.ID, nil
}

// adoptAfterCancel runs adoptAfterCancelledDispatch for each cancelled task
// until one adopts, then announces the change: the run's earlier answer
// (that it was cancelled) no longer stands.
func (s *TaskService) adoptAfterCancel(ctx context.Context, issue db.Issue, cancelledIDs []pgtype.UUID, replacementID pgtype.UUID) {
	for _, id := range cancelledIDs {
		runID, err := adoptAfterCancelledDispatch(ctx, s.Queries, issue.ID, id, replacementID)
		if err != nil {
			slog.Warn("move autopilot run to new task failed",
				"issue_id", util.UUIDToString(issue.ID),
				"task_id", util.UUIDToString(replacementID),
				"error", err,
			)
			return
		}
		if !runID.Valid {
			continue
		}
		if s.Bus != nil {
			s.Bus.Publish(events.Event{
				Type:        protocol.EventAutopilotRunResumed,
				WorkspaceID: util.UUIDToString(issue.WorkspaceID),
				ActorType:   "system",
				Payload: map[string]any{
					"run_id":   util.UUIDToString(runID),
					"issue_id": util.UUIDToString(issue.ID),
					"task_id":  util.UUIDToString(replacementID),
				},
			})
		}
		return
	}
}

// AdoptHandoffDispatch lets an open create_issue autopilot run follow the
// run an issue update just started for the issue's assignee (stax fork): a
// workflow handoff or a reassign. cancelledIDs are the tasks the update
// stopped (stopPreviousAssigneeRuns). The run's latest dispatch attempt is
// offered after them: the dispatch may have been stopped before the update,
// while the update stopped only unrelated runs (or none). The replacement is
// the assignee's newest unfinished task on the issue.
func (s *TaskService) AdoptHandoffDispatch(ctx context.Context, issue db.Issue, cancelledIDs []pgtype.UUID) {
	if !issue.AssigneeID.Valid {
		return
	}
	tasks, err := s.Queries.ListTasksByIssue(ctx, issue.ID) // newest first
	if err != nil {
		slog.Warn("handoff: list issue tasks failed", "issue_id", util.UUIDToString(issue.ID), "error", err)
		return
	}
	if id := latestDispatchAttempt(ctx, s.Queries, issue.ID, tasks); id.Valid && !slices.Contains(cancelledIDs, id) {
		cancelledIDs = append(cancelledIDs[:len(cancelledIDs):len(cancelledIDs)], id)
	}
	if len(cancelledIDs) == 0 {
		return
	}
	for _, t := range tasks {
		if isTerminalTaskStatus(t.Status) {
			continue
		}
		mine := false
		switch issue.AssigneeType.String {
		case "agent":
			mine = t.AgentID == issue.AssigneeID
		case "squad":
			mine = t.SquadID == issue.AssigneeID
		}
		if mine {
			s.adoptAfterCancel(ctx, issue, cancelledIDs, t.ID)
			return
		}
	}
}

// latestDispatchAttempt returns the newest task in the open create_issue
// run's dispatch chain, or an invalid UUID when the issue has no open run.
// tasks are the issue's tasks, newest first.
func latestDispatchAttempt(ctx context.Context, q *db.Queries, issueID pgtype.UUID, tasks []db.AgentTaskQueue) pgtype.UUID {
	run, err := q.GetAutopilotRunByIssue(ctx, issueID)
	if err != nil || !run.TaskID.Valid {
		return pgtype.UUID{}
	}
	chain := dispatchChainIDs(run.TaskID, tasks)
	for _, t := range tasks {
		if chain[t.ID] {
			return t.ID
		}
	}
	return run.TaskID
}
