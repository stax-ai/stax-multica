package service

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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
		inChain := map[pgtype.UUID]bool{run.TaskID: true}
		for i := len(tasks) - 1; i >= 0; i-- {
			if t := tasks[i]; t.RetryOfTaskID.Valid && inChain[t.RetryOfTaskID] {
				inChain[t.ID] = true
			}
		}
		if !inChain[replacedID] {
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
