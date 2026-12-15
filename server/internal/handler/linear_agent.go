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
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/redact"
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

// linearAgentRoute is one trigger whose filters took a session event.
type linearAgentRoute struct {
	workspace  db.Workspace
	autopilot  db.Autopilot
	deliveryID pgtype.UUID
	// run is the admitted run; nil when admission failed (admitErr says why).
	run      *db.AutopilotRun
	admitErr error
	// duplicate marks a redelivered Linear event whose run already exists.
	duplicate bool
}

// Issue lookups are retried briefly: without the issue, a session can't be
// routed by its assignee.
var (
	linearIssueLookupAttempts = 3
	linearIssueLookupBackoff  = 500 * time.Millisecond
	// linearStopRecheckDelay is how long Stop waits before checking again for
	// a task a dispatch in flight enqueued after the run was stopped.
	linearStopRecheckDelay = 3 * time.Second
	// linearStopRunWait bounds how long Stop waits for a worker that holds a
	// session's delivery to admit its run.
	linearStopRunWait = 10 * time.Second
)

func (h *Handler) processLinearAgentEvent(ctx context.Context, ev linearagent.SessionEvent, body []byte) {
	sessionID := ev.AgentSession.ID
	log := slog.With("linear_session_id", sessionID, "action", ev.Action)
	post := func(kind, text string, ephemeral bool) {
		if err := h.LinearAgent.CreateActivity(ctx, sessionID, kind, text, ephemeral); err != nil {
			log.Warn("linear agent: post activity failed", "kind", kind, "error", err)
		}
	}
	answer := func(kind, text string) {
		_ = linearagent.PostWithRetry(ctx, h.LinearAgent, linearagent.DefaultRetry, sessionID, kind, text)
	}

	if ev.IsStop() {
		h.stopLinearAgentSession(ctx, sessionID, answer)
		return
	}

	// Acknowledge first: Linear marks a session unresponsive when no activity
	// arrives within 10 seconds of "created".
	post(linearagent.ActivityThought, "Got it. Finding the right Multica workspace for this.", true)

	var issue *linearagent.Issue
	if id := ev.IssueID(); id != "" {
		is, err := h.loadLinearIssue(ctx, id)
		if err != nil {
			// Routing without the issue would read it as unassigned and send
			// someone's issue to triage. Fail closed instead.
			log.Warn("linear agent: load issue failed", "error", err)
			answer(linearagent.ActivityError, "Multica couldn't read this Linear issue, so it can't tell whose it is. Nothing was started. Try again in a minute.")
			return
		}
		issue = &is
	}
	enriched, err := linearagent.Enrich(body, issue, ev.CreatorID())
	if err != nil {
		answer(linearagent.ActivityError, "Multica could not read this request.")
		return
	}

	routes, err := h.routeLinearAgentEvent(ctx, ev, enriched)
	if err != nil {
		log.Error("linear agent: route failed", "error", err)
		answer(linearagent.ActivityError, "Multica hit an error while starting this request. Nothing was started. Try again in a minute.")
		return
	}
	if len(routes) == 0 {
		answer(linearagent.ActivityResponse, noLinearAgentRouteMessage(issue))
		return
	}

	identifier := ev.IssueIdentifier()
	if issue != nil && issue.Identifier != "" {
		identifier = issue.Identifier
	}
	if _, err := h.Queries.UpsertLinearAgentSession(ctx, db.UpsertLinearAgentSessionParams{
		LinearSessionID:       sessionID,
		WorkspaceID:           routes[0].workspace.ID,
		LinearIssueID:         ev.IssueID(),
		LinearIssueIdentifier: identifier,
	}); err != nil {
		log.Warn("linear agent: save session failed", "error", err)
	}

	var started, queued []string
	for _, rt := range routes {
		name := fmt.Sprintf("%s in %s", rt.autopilot.Title, rt.workspace.Name)
		switch {
		case rt.duplicate:
			continue
		case rt.run == nil && !rt.deliveryID.Valid:
			// Nothing was recorded, so nothing will start.
			answer(linearagent.ActivityError, fmt.Sprintf("Multica could not start %s. Try again in a minute.", name))
			continue
		case rt.run == nil:
			var quotaErr *service.AutopilotQuotaExceededError
			if errors.As(rt.admitErr, &quotaErr) {
				if _, err := h.Queries.ClaimLinearAgentSessionDeliveryResponse(ctx, rt.deliveryID); err == nil {
					answer(linearagent.ActivityError, fmt.Sprintf("%s did not start: the workspace has used its autopilot run quota.", name))
				}
				continue
			}
			// The delivery stays queued and the delivery worker admits it on
			// its next pass; its outcome is posted like any other run's.
			queued = append(queued, name)
		case rt.run.Status == "skipped":
			// The skipped run's own outcome answers the session.
			continue
		default:
			started = append(started, name)
		}
		if h.cfg.AppURL != "" {
			link := fmt.Sprintf("%s/%s/autopilots/%s", h.cfg.AppURL, rt.workspace.Slug, uuidToString(rt.autopilot.ID))
			if err := h.LinearAgent.AddExternalURL(ctx, sessionID, "Multica: "+rt.workspace.Name, link); err != nil {
				log.Warn("linear agent: add external url failed", "error", err)
			}
		}
	}
	var parts []string
	if len(started) > 0 {
		parts = append(parts, "Started "+strings.Join(started, " and ")+".")
	}
	if len(queued) > 0 {
		parts = append(parts, "Queued "+strings.Join(queued, " and ")+"; it will start shortly.")
	}
	// The worker is only woken after this, but its poll can still pick a
	// delivery up first. Linear shows the last activity as the session's
	// state, so never post "Started" after a final answer.
	if len(parts) > 0 && !h.linearAgentSessionAnswered(ctx, routes) {
		post(linearagent.ActivityThought, strings.Join(parts, " ")+" I'll post the result here.", false)
	}
	if h.WebhookDeliveryWorker != nil {
		h.WebhookDeliveryWorker.Notify()
	}
}

// linearAgentSessionAnswered reports whether every started or queued route's
// delivery already has its final answer.
func (h *Handler) linearAgentSessionAnswered(ctx context.Context, routes []linearAgentRoute) bool {
	pending := 0
	for _, rt := range routes {
		if rt.duplicate || !rt.deliveryID.Valid || (rt.run != nil && rt.run.Status == "skipped") {
			continue
		}
		pending++
		d, err := h.Queries.GetLinearAgentSessionDelivery(ctx, rt.deliveryID)
		if err != nil || !d.RespondedAt.Valid {
			return false
		}
	}
	return pending > 0
}

// loadLinearIssue reads the session's issue, retrying transient failures.
func (h *Handler) loadLinearIssue(ctx context.Context, id string) (linearagent.Issue, error) {
	var err error
	wait := linearIssueLookupBackoff
	for attempt := 1; attempt <= linearIssueLookupAttempts; attempt++ {
		var is linearagent.Issue
		if is, err = h.LinearAgent.GetIssue(ctx, id); err == nil {
			return is, nil
		}
		if attempt == linearIssueLookupAttempts {
			break
		}
		select {
		case <-ctx.Done():
			return linearagent.Issue{}, ctx.Err()
		case <-time.After(wait):
			wait *= 3
		}
	}
	return linearagent.Issue{}, err
}

// routeLinearAgentEvent admits the event to every linear-agent trigger whose
// event filters match, in the workspaces allowed to take Linear sessions. A
// trigger must condition every filter on the payload: a filter without
// conditions would take every session from every workspace.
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
		if !linearAgentFiltersConditioned(trig.EventFilters) {
			slog.Warn("linear agent: trigger has a filter without conditions, skipping", "trigger_id", uuidToString(trig.ID))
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
		if !h.LinearAgent.WorkspaceAllowed(workspace.Slug) {
			slog.Warn("linear agent: workspace not allowed to take sessions, skipping", "trigger_id", uuidToString(trig.ID))
			continue
		}
		rt := linearAgentRoute{workspace: workspace, autopilot: autopilot}
		rt.deliveryID, rt.run, rt.duplicate, rt.admitErr = h.admitLinearAgentDelivery(ctx, trig, autopilot, ev.AgentSession.ID, enriched, envelopeBytes, envelope.Event, ev.DedupeKey())
		if rt.admitErr != nil {
			slog.Warn("linear agent: admit failed", "trigger_id", uuidToString(trig.ID), "error", rt.admitErr)
		}
		routes = append(routes, rt)
	}
	return routes, nil
}

// admitLinearAgentDelivery records a webhook delivery for one trigger, links
// it to the Linear session in the same transaction, and admits its run the
// way the public autopilot webhook does, so the delivery worker can never
// start a run the session doesn't know about. It does not wake the worker:
// the caller does, after telling the session what started. The stored raw
// body is the enriched payload, so the worker re-derives the same envelope.
//
// It returns the delivery (invalid when none was recorded), the admitted run
// (nil when admission failed or is still pending), and whether this was a
// redelivery of an event already recorded.
func (h *Handler) admitLinearAgentDelivery(
	ctx context.Context,
	trig db.ListLinearAgentWebhookTriggersRow,
	autopilot db.Autopilot,
	sessionID string,
	enriched, envelopeBytes []byte,
	event, dedupeKey string,
) (pgtype.UUID, *db.AutopilotRun, bool, error) {
	headers, _ := json.Marshal(map[string]any{"x-event-type": event, "user-agent": "Linear-Agent-Ingress"})
	delivery, dup, err := h.persistLinearAgentDelivery(ctx, persistDeliveryInput{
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
	}, sessionID)
	if err != nil {
		return pgtype.UUID{}, nil, false, err
	}
	if dup {
		run, err := h.Queries.GetAutopilotRunByWebhookDelivery(ctx, delivery.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return delivery.ID, nil, true, nil
		}
		if err != nil {
			return delivery.ID, nil, true, err
		}
		return delivery.ID, &run, true, nil
	}
	run, err := h.AutopilotService.AdmitAutopilotWebhookDelivery(ctx, autopilot, trig.ID, envelopeBytes, delivery.ID)
	if err != nil {
		var quotaErr *service.AutopilotQuotaExceededError
		if errors.As(err, &quotaErr) {
			h.finaliseDeliveryTerminalCtx(ctx, delivery.ID, deliveryStatusIgnored, http.StatusOK,
				map[string]any{"status": "ignored", "reason_code": "quota_exceeded"}, quotaErr.Error(), "quota_exceeded")
			return delivery.ID, nil, false, err
		}
		// The delivery stays queued; the caller wakes the worker.
		return delivery.ID, nil, false, err
	}
	bodyJSON, _ := json.Marshal(map[string]any{"status": "accepted", "run_id": uuidToString(run.ID)})
	if _, err := h.Queries.AcknowledgeWebhookDelivery(ctx, db.AcknowledgeWebhookDeliveryParams{
		ID:             delivery.ID,
		ResponseStatus: pgtype.Int4{Int32: http.StatusOK, Valid: true},
		ResponseBody:   pgtype.Text{String: string(bodyJSON), Valid: true},
	}); err != nil {
		slog.Warn("linear agent: persist acknowledgement failed", "delivery_id", uuidToString(delivery.ID), "error", err)
	}
	return delivery.ID, run, false, nil
}

// persistLinearAgentDelivery stores a delivery and its session link in one
// transaction. A redelivery (dedupe collision) returns the original delivery,
// linking it if it somehow isn't.
func (h *Handler) persistLinearAgentDelivery(ctx context.Context, in persistDeliveryInput, sessionID string) (db.WebhookDelivery, bool, error) {
	link := func(q *db.Queries, deliveryID pgtype.UUID) error {
		return q.CreateLinearAgentSessionDelivery(ctx, db.CreateLinearAgentSessionDeliveryParams{
			WebhookDeliveryID: deliveryID,
			LinearSessionID:   sessionID,
			WorkspaceID:       in.WorkspaceID,
		})
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.WebhookDelivery{}, false, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	params := db.CreateWebhookDeliveryParams{
		ID:              dbid.NewV7(),
		WorkspaceID:     in.WorkspaceID,
		AutopilotID:     in.AutopilotID,
		TriggerID:       in.TriggerID,
		Provider:        in.Provider,
		Event:           in.Event,
		SignatureStatus: in.SignatureStatus,
		Status:          deliveryStatusQueued,
		SelectedHeaders: in.SelectedHeaders,
		RawBody:         in.RawBody,
		DedupeKey:       pgtype.Text{String: in.DedupeKey, Valid: in.DedupeKey != ""},
		DedupeSource:    pgtype.Text{String: in.DedupeSource, Valid: in.DedupeKey != ""},
		ContentType:     pgtype.Text{String: in.ContentType, Valid: in.ContentType != ""},
	}
	delivery, err := qtx.CreateWebhookDelivery(ctx, params)
	if err == nil {
		if err := link(qtx, delivery.ID); err != nil {
			return db.WebhookDelivery{}, false, fmt.Errorf("link linear session: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return db.WebhookDelivery{}, false, err
		}
		return delivery, false, nil
	}
	if !isUniqueViolation(err) || in.DedupeKey == "" {
		return db.WebhookDelivery{}, false, err
	}
	_ = tx.Rollback(ctx)
	existing, err := h.Queries.GetWebhookDeliveryByTriggerAndDedupe(ctx, db.GetWebhookDeliveryByTriggerAndDedupeParams{
		TriggerID: in.TriggerID,
		DedupeKey: pgtype.Text{String: in.DedupeKey, Valid: true},
	})
	if err != nil {
		return db.WebhookDelivery{}, false, fmt.Errorf("lookup duplicate delivery: %w", err)
	}
	if err := link(h.Queries, existing.ID); err != nil {
		return db.WebhookDelivery{}, false, fmt.Errorf("link linear session: %w", err)
	}
	return existing, true, nil
}

// answerLinearAgentDeliveryWithoutRun tells a session that its queued
// delivery ended without a run (the worker gave up, the quota ran out, or the
// trigger or autopilot was turned off), since no run_done will ever come.
// The delivery worker calls it for every delivery it finishes without a run.
func (h *Handler) answerLinearAgentDeliveryWithoutRun(ctx context.Context, deliveryID pgtype.UUID, reason string) {
	if !h.LinearAgent.Enabled() || h.Queries == nil {
		return
	}
	sd, err := h.Queries.ClaimLinearAgentSessionDeliveryResponse(ctx, deliveryID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("linear agent: claim delivery response failed", "delivery_id", uuidToString(deliveryID), "error", err)
		}
		return
	}
	body := "Multica could not start this request."
	if msg := linearAgentDeliveryReason(reason); msg != "" {
		body = "Multica could not start this request: " + msg
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), linearAgentProcessTimeout)
	go func() {
		defer cancel()
		if err := linearagent.PostWithRetry(ctx, h.LinearAgent, linearagent.DefaultRetry, sd.LinearSessionID, linearagent.ActivityError, body); err != nil {
			if rerr := h.Queries.ReleaseLinearAgentSessionDeliveryResponse(ctx, deliveryID); rerr != nil {
				slog.Warn("linear agent: release claim failed", "delivery_id", uuidToString(deliveryID), "error", rerr)
			}
		}
	}()
}

// linearAgentDeliveryReason turns a worker's stored reason into a sentence.
func linearAgentDeliveryReason(reason string) string {
	switch reason {
	case "trigger_disabled":
		return "its trigger was turned off."
	case "autopilot_paused":
		return "the autopilot is paused."
	case "autopilot_archived":
		return "the autopilot was archived."
	case "", "stopped from Linear":
		return ""
	}
	return linearagent.Truncate(redact.Text(reason), 500)
}

// stopLinearAgentSession stops the session's unfinished runs when someone
// presses Stop in Linear, and answers once. Each stopped delivery's response
// is claimed before its run is stopped, so the run's own outcome (cancelled
// or failed) posts nothing more.
func (h *Handler) stopLinearAgentSession(ctx context.Context, sessionID string, answer func(kind, text string)) {
	deliveries, err := h.Queries.ListLinearAgentSessionDeliveries(ctx, sessionID)
	if err != nil {
		answer(linearagent.ActivityError, "Multica could not look up this session to stop it.")
		return
	}
	const reason = "stopped from Linear"
	stopped, failed := 0, 0
	var recheck []pgtype.UUID
	for _, d := range deliveries {
		if d.RespondedAt.Valid {
			continue
		}
		run, err := h.Queries.GetAutopilotRunByWebhookDelivery(ctx, d.WebhookDeliveryID)
		if errors.Is(err, pgx.ErrNoRows) {
			// Not admitted yet. Stop the queued delivery, unless a worker
			// holds it, in which case wait for the run it admits.
			if _, cerr := h.Queries.CancelQueuedLinearAgentDelivery(ctx, d.WebhookDeliveryID); cerr == nil {
				if _, err := h.Queries.ClaimLinearAgentSessionDeliveryResponse(ctx, d.WebhookDeliveryID); err == nil {
					stopped++
				}
				continue
			}
			run, err = h.waitForLinearAgentRun(ctx, d.WebhookDeliveryID)
		}
		if err != nil {
			slog.Warn("linear agent: stop: load run failed", "linear_session_id", sessionID, "error", err)
			failed++
			continue
		}
		switch run.Status {
		case "completed", "failed", "skipped":
			continue // its outcome answers the session
		}
		if _, err := h.Queries.ClaimLinearAgentSessionDeliveryResponse(ctx, d.WebhookDeliveryID); err != nil {
			continue // answered meanwhile
		}
		ok, err := h.AutopilotService.StopAutopilotRun(ctx, run.ID, reason)
		if err != nil || !ok {
			// Let the run's own outcome answer the session.
			if rerr := h.Queries.ReleaseLinearAgentSessionDeliveryResponse(ctx, d.WebhookDeliveryID); rerr != nil {
				slog.Warn("linear agent: stop: release claim failed", "linear_session_id", sessionID, "error", rerr)
			}
			if err != nil {
				slog.Warn("linear agent: stop run failed", "linear_session_id", sessionID, "run_id", uuidToString(run.ID), "error", err)
				failed++
			}
			continue
		}
		stopped++
		recheck = append(recheck, run.ID)
	}
	switch {
	case failed > 0 && stopped > 0:
		answer(linearagent.ActivityError, "Multica stopped part of this session but could not stop everything. Check the runs in Multica.")
	case failed > 0:
		answer(linearagent.ActivityError, "Multica could not stop this session's run. Check it in Multica.")
	case stopped > 0:
		answer(linearagent.ActivityResponse, "Stopped.")
	default:
		answer(linearagent.ActivityResponse, "Nothing was running for this session.")
	}
	if len(recheck) == 0 {
		return
	}
	// A dispatch that was in flight can enqueue its task after the run was
	// stopped; cancel any that appeared.
	select {
	case <-ctx.Done():
		return
	case <-time.After(linearStopRecheckDelay):
	}
	for _, id := range recheck {
		if _, err := h.AutopilotService.StopAutopilotRun(ctx, id, reason); err != nil {
			slog.Warn("linear agent: stop recheck failed", "run_id", uuidToString(id), "error", err)
		}
	}
}

// waitForLinearAgentRun waits briefly for a worker holding a delivery to
// admit its run.
func (h *Handler) waitForLinearAgentRun(ctx context.Context, deliveryID pgtype.UUID) (db.AutopilotRun, error) {
	deadline := time.Now().Add(linearStopRunWait)
	for {
		run, err := h.Queries.GetAutopilotRunByWebhookDelivery(ctx, deliveryID)
		if err == nil || !errors.Is(err, pgx.ErrNoRows) || time.Now().After(deadline) {
			return run, err
		}
		select {
		case <-ctx.Done():
			return db.AutopilotRun{}, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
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

// linearAgentFiltersConditioned reports whether a trigger has at least one
// event filter and every filter tests the payload.
func linearAgentFiltersConditioned(raw []byte) bool {
	var filters []WebhookEventFilter
	if err := json.Unmarshal(raw, &filters); err != nil || len(filters) == 0 {
		return false
	}
	for _, f := range filters {
		if len(f.Conditions) == 0 {
			return false
		}
	}
	return true
}
