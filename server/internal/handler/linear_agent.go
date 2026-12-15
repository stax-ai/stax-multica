package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/linearagent"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// LinearAgentTriggerLabel marks the webhook triggers the Linear agent ingress
// routes to. Each such trigger's event filters decide which sessions it takes,
// typically by the Linear issue's assignee (issue.assigneeId) or, for a triage
// workspace, unassigned issues (issue.assigned equals false).
const LinearAgentTriggerLabel = "linear-agent"

// linearAgentProcessTimeout bounds the background work after the webhook has
// been acknowledged (Linear wants the HTTP answer within 5 seconds and a first
// activity within 10).
const linearAgentProcessTimeout = 2 * time.Minute

// HandleLinearAgentWebhook receives the Linear agent app's webhooks. Only
// AgentSessionEvent deliveries do anything. The signature is checked against
// LINEAR_AGENT_WEBHOOK_SECRET, the request is answered at once, and the
// session is routed in the background.
func (h *Handler) HandleLinearAgentWebhook(w http.ResponseWriter, r *http.Request) {
	if !h.LinearAgent.Enabled() || !featureflags.LinearAgentsEnabled(r.Context(), h.FeatureFlags) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload too large")
			return
		}
		writeError(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	if err := linearagent.VerifySignature(h.LinearAgent.WebhookSecret(), r.Header.Get(linearagent.SignatureHeader), body, time.Now()); err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	ev, ok, err := linearagent.ParseSessionEvent(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ignored"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "accepted"})

	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), linearAgentProcessTimeout)
	go func() {
		defer cancel()
		h.processLinearAgentEvent(ctx, ev, body)
	}()
}

// linearAgentRoute is one trigger that took a session event.
type linearAgentRoute struct {
	workspace db.Workspace
	autopilot db.Autopilot
	run       *db.AutopilotRun
}

func (h *Handler) processLinearAgentEvent(ctx context.Context, ev linearagent.SessionEvent, body []byte) {
	sessionID := ev.AgentSession.ID
	log := slog.With("linear_session_id", sessionID, "action", ev.Action)
	post := func(kind, text string, ephemeral bool) {
		if err := h.LinearAgent.CreateActivity(ctx, sessionID, kind, text, ephemeral); err != nil {
			log.Warn("linear agent: post activity failed", "kind", kind, "error", err)
		}
	}

	if ev.IsStop() {
		h.stopLinearAgentSession(ctx, sessionID, post)
		return
	}

	// Acknowledge first: Linear marks a session unresponsive when no activity
	// arrives within 10 seconds of "created".
	post(linearagent.ActivityThought, "Got it. Finding the right Multica workspace for this.", true)

	var issue *linearagent.Issue
	if id := ev.IssueID(); id != "" {
		is, err := h.LinearAgent.GetIssue(ctx, id)
		if err != nil {
			log.Warn("linear agent: load issue failed", "error", err)
		} else {
			issue = &is
		}
	}
	enriched, err := linearagent.Enrich(body, issue, ev.CreatorID())
	if err != nil {
		post(linearagent.ActivityError, "Multica could not read this request.", false)
		return
	}

	routes, err := h.routeLinearAgentEvent(ctx, ev, enriched)
	if err != nil {
		log.Error("linear agent: route failed", "error", err)
		post(linearagent.ActivityError, "Multica hit an error while starting this request. Try again in a minute.", false)
		return
	}
	if len(routes) == 0 {
		post(linearagent.ActivityResponse, noLinearAgentRouteMessage(issue), false)
		return
	}

	identifier := ev.IssueIdentifier()
	if issue != nil && issue.Identifier != "" {
		identifier = issue.Identifier
	}
	var started []string
	for i, rt := range routes {
		if i == 0 {
			if _, err := h.Queries.UpsertLinearAgentSession(ctx, db.UpsertLinearAgentSessionParams{
				LinearSessionID:       sessionID,
				WorkspaceID:           rt.workspace.ID,
				LinearIssueID:         ev.IssueID(),
				LinearIssueIdentifier: identifier,
			}); err != nil {
				log.Warn("linear agent: save session failed", "error", err)
			}
		}
		if err := h.Queries.CreateLinearAgentSessionRun(ctx, db.CreateLinearAgentSessionRunParams{
			AutopilotRunID:  rt.run.ID,
			LinearSessionID: sessionID,
			WorkspaceID:     rt.workspace.ID,
		}); err != nil {
			log.Warn("linear agent: save session run failed", "error", err)
		}
		if h.cfg.AppURL != "" {
			link := fmt.Sprintf("%s/%s/autopilots/%s", h.cfg.AppURL, rt.workspace.Slug, uuidToString(rt.autopilot.ID))
			if err := h.LinearAgent.AddExternalURL(ctx, sessionID, "Multica: "+rt.workspace.Name, link); err != nil {
				log.Warn("linear agent: add external url failed", "error", err)
			}
		}
		if rt.run.Status == "skipped" {
			reason := "it was skipped"
			if rt.run.FailureReason.Valid && rt.run.FailureReason.String != "" {
				reason = rt.run.FailureReason.String
			}
			if _, err := h.Queries.ClaimLinearAgentSessionRunResponse(ctx, rt.run.ID); err == nil {
				post(linearagent.ActivityError, fmt.Sprintf("%s in %s did not start: %s", rt.autopilot.Title, rt.workspace.Name, reason), false)
			}
			continue
		}
		started = append(started, fmt.Sprintf("%s in %s", rt.autopilot.Title, rt.workspace.Name))
	}
	if len(started) > 0 {
		post(linearagent.ActivityThought, "Started "+strings.Join(started, " and ")+". I'll post the result here.", false)
	}
}

// routeLinearAgentEvent admits the event to every linear-agent trigger whose
// event filters match. Triggers without filters are skipped: a catch-all would
// take every session from every workspace.
func (h *Handler) routeLinearAgentEvent(ctx context.Context, ev linearagent.SessionEvent, enriched []byte) ([]linearAgentRoute, error) {
	envelope, err := normalizeWebhookPayload(enriched, linearAgentHeaders())
	if err != nil {
		return nil, err
	}
	envelopeBytes, err := json.Marshal(envelope)
	if err != nil {
		return nil, err
	}
	triggers, err := h.Queries.ListLinearAgentWebhookTriggers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list triggers: %w", err)
	}
	var routes []linearAgentRoute
	for _, trig := range triggers {
		if !hasWebhookEventFilters(trig.EventFilters) {
			slog.Warn("linear agent: trigger has no event filters, skipping", "trigger_id", uuidToString(trig.ID))
			continue
		}
		if decision := evaluateWebhookTriggerScope(trig.EventFilters, envelope); !decision.Allowed {
			continue
		}
		autopilot, err := h.Queries.GetAutopilot(ctx, trig.AutopilotID)
		if err != nil || uuidToString(autopilot.WorkspaceID) != uuidToString(trig.AutopilotWorkspaceID) || autopilot.Status != "active" {
			continue
		}
		workspace, err := h.Queries.GetWorkspace(ctx, autopilot.WorkspaceID)
		if err != nil {
			continue
		}
		run, err := h.admitLinearAgentDelivery(ctx, trig, autopilot, enriched, envelopeBytes, envelope.Event, ev.DedupeKey())
		if err != nil {
			slog.Warn("linear agent: admit failed", "trigger_id", uuidToString(trig.ID), "error", err)
			continue
		}
		if run == nil {
			continue
		}
		routes = append(routes, linearAgentRoute{workspace: workspace, autopilot: autopilot, run: run})
	}
	return routes, nil
}

// admitLinearAgentDelivery records a webhook delivery for one trigger and
// admits its run, the same way the public autopilot webhook does. The stored
// raw body is the enriched payload, so the delivery worker re-derives the same
// envelope. A duplicate delivery (Linear retry) returns its existing run.
func (h *Handler) admitLinearAgentDelivery(
	ctx context.Context,
	trig db.ListLinearAgentWebhookTriggersRow,
	autopilot db.Autopilot,
	enriched, envelopeBytes []byte,
	event, dedupeKey string,
) (*db.AutopilotRun, error) {
	headers, _ := json.Marshal(map[string]any{"x-event-type": event, "user-agent": "Linear-Agent-Ingress"})
	delivery, dup, err := h.persistInboundDeliveryCtx(ctx, persistDeliveryInput{
		WorkspaceID:     autopilot.WorkspaceID,
		AutopilotID:     autopilot.ID,
		TriggerID:       trig.ID,
		Provider:        "generic",
		Event:           event,
		DedupeKey:       dedupeKey,
		DedupeSource:    "linear-agent",
		SignatureStatus: sigStatusValid,
		ContentType:     "application/json",
		RawBody:         enriched,
		SelectedHeaders: headers,
	})
	if err != nil {
		return nil, err
	}
	if dup {
		run, err := h.Queries.GetAutopilotRunByWebhookDelivery(ctx, delivery.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &run, nil
	}
	run, err := h.AutopilotService.AdmitAutopilotWebhookDelivery(ctx, autopilot, trig.ID, envelopeBytes, delivery.ID)
	if err != nil {
		var quotaErr *service.AutopilotQuotaExceededError
		if errors.As(err, &quotaErr) {
			h.finaliseDeliveryTerminalCtx(ctx, delivery.ID, deliveryStatusIgnored, http.StatusOK,
				map[string]any{"status": "ignored", "reason_code": "quota_exceeded"}, quotaErr.Error(), "quota_exceeded")
			return nil, err
		}
		if h.WebhookDeliveryWorker != nil {
			h.WebhookDeliveryWorker.Notify()
		}
		return nil, err
	}
	bodyJSON, _ := json.Marshal(map[string]any{"status": "accepted", "run_id": uuidToString(run.ID)})
	if _, err := h.Queries.AcknowledgeWebhookDelivery(ctx, db.AcknowledgeWebhookDeliveryParams{
		ID:             delivery.ID,
		ResponseStatus: pgtype.Int4{Int32: http.StatusOK, Valid: true},
		ResponseBody:   pgtype.Text{String: string(bodyJSON), Valid: true},
	}); err != nil {
		slog.Warn("linear agent: persist acknowledgement failed", "delivery_id", uuidToString(delivery.ID), "error", err)
	}
	if h.WebhookDeliveryWorker != nil {
		h.WebhookDeliveryWorker.Notify()
	}
	return run, nil
}

// stopLinearAgentSession cancels the session's unfinished runs when someone
// presses Stop in Linear.
func (h *Handler) stopLinearAgentSession(ctx context.Context, sessionID string, post func(kind, text string, ephemeral bool)) {
	runs, err := h.Queries.ListLinearAgentSessionRunsForSession(ctx, sessionID)
	if err != nil {
		post(linearagent.ActivityError, "Multica could not look up this session to stop it.", false)
		return
	}
	stopped := 0
	for _, sr := range runs {
		run, err := h.Queries.GetAutopilotRun(ctx, sr.AutopilotRunID)
		if err != nil || !run.TaskID.Valid {
			continue
		}
		task, err := h.Queries.GetAgentTask(ctx, run.TaskID)
		if err != nil || isTerminalTaskStatus(task.Status) {
			continue
		}
		if _, err := h.TaskService.CancelTask(ctx, task.ID); err == nil {
			stopped++
		}
	}
	if stopped == 0 {
		post(linearagent.ActivityResponse, "Nothing was running for this session.", false)
		return
	}
	post(linearagent.ActivityResponse, "Stopped.", false)
}

func noLinearAgentRouteMessage(issue *linearagent.Issue) string {
	if issue != nil && issue.AssigneeID != "" {
		return fmt.Sprintf("No Multica workspace takes issues assigned to %s. Assign the issue to an engineer who works with Multica agents, or unassign it so triage picks it up.", issue.Assignee)
	}
	return "No Multica workspace is set up to take this request yet."
}

func linearAgentHeaders() http.Header {
	hdr := http.Header{}
	hdr.Set("Content-Type", "application/json")
	return hdr
}

func hasWebhookEventFilters(raw []byte) bool {
	var filters []WebhookEventFilter
	if err := json.Unmarshal(raw, &filters); err != nil {
		return false
	}
	return len(filters) > 0
}
