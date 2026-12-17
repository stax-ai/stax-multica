package handler

import (
	"context"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// PayloadDeferAutopilotSync marks an issue:updated payload whose write will
// enqueue a run for the issue's assignee (stax fork). The autopilot listener
// skips such an update and the handler settles the autopilot run itself once
// the run is enqueued: issue:updated goes out first, so a delivery status
// (in_review/done) after a cancelled dispatch would otherwise complete the
// run before the new run exists for it to follow.
const PayloadDeferAutopilotSync = "defer_autopilot_sync"

// syncDeferredAutopilotRun applies the issue status to its autopilot run
// after the update's run was enqueued (and, if it applied, adopted).
func (h *Handler) syncDeferredAutopilotRun(ctx context.Context, deferred bool, issue db.Issue) {
	if !deferred || h.AutopilotService == nil {
		return
	}
	h.AutopilotService.SyncRunFromIssue(ctx, issue)
}
