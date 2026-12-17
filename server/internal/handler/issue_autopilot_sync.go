package handler

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// PayloadDeferAutopilotSync marks an issue:updated payload whose write will
// enqueue a run for the issue's assignee (stax fork). The autopilot listener
// skips such an update and the handler settles the autopilot run itself once
// the run is enqueued: issue:updated goes out first, so a delivery status
// (in_review/done) after a cancelled dispatch would otherwise complete the
// run before the new run exists for it to follow. Internal only: it is
// stripped from the WebSocket fanout (internalOnlyPayloadKeys).
const PayloadDeferAutopilotSync = "defer_autopilot_sync"

// syncDeferredAutopilotRun applies the issue status to its autopilot run
// after the update's run was enqueued (and, if it applied, adopted). The
// issue write is committed, so a client disconnect must not skip it.
func (h *Handler) syncDeferredAutopilotRun(ctx context.Context, deferred bool, issue db.Issue, stoppedRuns []pgtype.UUID, outcome *IssueRunOutcome) {
	if !deferredAutopilotSyncApplies(deferred, stoppedRuns, outcome) || h.AutopilotService == nil {
		return
	}
	h.AutopilotService.SyncRunFromIssue(context.WithoutCancel(ctx), issue)
}

// deferredAutopilotSyncApplies reports whether the deferred sync should run.
// When the update stopped runs (possibly the run's dispatch) but started none
// (the enqueue failed or coalesced), the run is left to the stopped
// dispatch's cancellation, as when issue:updated saw it still running: a
// sync now would complete it and tell Linear "Done." instead of "cancelled".
func deferredAutopilotSyncApplies(deferred bool, stoppedRuns []pgtype.UUID, outcome *IssueRunOutcome) bool {
	if !deferred {
		return false
	}
	queued := outcome != nil && outcome.Status == DispatchQueued
	return queued || len(stoppedRuns) == 0
}
