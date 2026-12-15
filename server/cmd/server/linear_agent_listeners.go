package main

import (
	"context"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/linearagent"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// registerLinearAgentListeners posts Multica outcomes back into Linear agent
// sessions (stax fork). It does nothing unless the Linear agent app is
// configured (h.LinearAgent non-nil) and the linear_agents flag is on.
func registerLinearAgentListeners(bus *events.Bus, h *handler.Handler, flags *featureflag.Service) {
	if h == nil || !h.LinearAgent.Enabled() {
		return
	}
	relay := &linearagent.Relay{
		Queries: h.Queries,
		Poster:  h.LinearAgent,
		Enabled: func(ctx context.Context) bool { return featureflags.LinearAgentsEnabled(ctx, flags) },
		AppURL:  appURLFromEnv(),
		// Comments are mirrored only from workspaces allowed to take sessions.
		WorkspaceAllowed: h.LinearAgent.WorkspaceAllowed,
	}
	subscribeLinearAgentRelay(bus, relay)
}

// subscribeLinearAgentRelay wires the relay to run and comment events. Each
// handler runs in its own goroutine: a Linear API call must never hold up the
// synchronous bus.
func subscribeLinearAgentRelay(bus *events.Bus, relay *linearagent.Relay) {
	ctx := context.Background()
	// autopilot:run_done fires once a run settles, however it ends: its task
	// finished (a run_only task fails terminally, never retried), its
	// create_issue task settled it, or it was skipped or failed at dispatch.
	bus.Subscribe(protocol.EventAutopilotRunDone, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		runID, _ := payload["run_id"].(string)
		status, _ := payload["status"].(string)
		if runID == "" {
			return
		}
		go relay.OnRunDone(ctx, runID, status)
	})
	// A create_issue run stays open when its task is cancelled, so no
	// run_done fires for it: answer the session from the cancellation.
	bus.Subscribe(protocol.EventTaskCancelled, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		taskID, _ := payload["task_id"].(string)
		if taskID == "" {
			return
		}
		go relay.OnTaskCancelled(ctx, taskID)
	})

	// A cancelled create_issue run picked up again by a rerun or a workflow
	// handoff: the cancellation answer no longer stands.
	bus.Subscribe(protocol.EventAutopilotRunResumed, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		runID, _ := payload["run_id"].(string)
		if runID == "" {
			return
		}
		go relay.OnRunResumed(ctx, runID)
	})

	bus.Subscribe(protocol.EventCommentCreated, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		var issueID, content, authorType, authorID string
		switch c := payload["comment"].(type) {
		case handler.CommentResponse:
			issueID, content, authorType, authorID = c.IssueID, c.Content, c.AuthorType, c.AuthorID
		case map[string]any:
			issueID, _ = c["issue_id"].(string)
			content, _ = c["content"].(string)
			authorType, _ = c["author_type"].(string)
			authorID, _ = c["author_id"].(string)
		default:
			return
		}
		if authorType != "agent" || issueID == "" {
			return
		}
		go relay.OnAgentComment(ctx, issueID, authorID, content)
	})
}
