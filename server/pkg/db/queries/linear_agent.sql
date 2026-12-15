-- name: ListLinearAgentWebhookTriggers :many
-- Every enabled webhook trigger labelled "linear-agent" on an active
-- autopilot, across workspaces. The Linear agent ingress evaluates each
-- trigger's event filters against a session event to pick where it goes.
SELECT t.*, a.workspace_id AS autopilot_workspace_id
FROM autopilot_trigger t
JOIN autopilot a ON a.id = t.autopilot_id
WHERE t.kind = 'webhook'
  AND t.enabled
  AND t.label = 'linear-agent'
  AND a.status = 'active'
ORDER BY t.created_at, t.id;

-- name: UpsertLinearAgentSession :one
INSERT INTO linear_agent_session (
    linear_session_id, workspace_id, linear_issue_id, linear_issue_identifier
) VALUES ($1, $2, $3, $4)
ON CONFLICT (linear_session_id) DO UPDATE
SET workspace_id = EXCLUDED.workspace_id,
    linear_issue_id = EXCLUDED.linear_issue_id,
    linear_issue_identifier = EXCLUDED.linear_issue_identifier,
    updated_at = now()
RETURNING *;

-- name: CreateLinearAgentSessionDelivery :exec
INSERT INTO linear_agent_session_delivery (webhook_delivery_id, linear_session_id, workspace_id)
VALUES ($1, $2, $3)
ON CONFLICT (webhook_delivery_id) DO NOTHING;

-- name: ClaimLinearAgentSessionDeliveryResponse :one
-- Marks a delivery's outcome as answered. Returns no row when the delivery
-- is not a Linear session's or it was already answered.
UPDATE linear_agent_session_delivery
SET responded_at = now()
WHERE webhook_delivery_id = $1
  AND responded_at IS NULL
RETURNING *;

-- name: ListLinearAgentSessionDeliveries :many
SELECT * FROM linear_agent_session_delivery
WHERE linear_session_id = $1
ORDER BY created_at DESC;

-- name: CancelQueuedLinearAgentDelivery :one
-- Stops a Linear session's delivery that has no run yet and that no worker
-- holds, so the delivery worker never dispatches it. Returns no row when the
-- delivery has moved on (or a worker holds its lease).
UPDATE webhook_delivery
SET status = 'ignored',
    error = 'stopped from Linear',
    reason_code = 'stopped',
    last_attempt_at = now()
WHERE id = $1
  AND status = 'queued'
  AND (lease_expires_at IS NULL OR lease_expires_at <= now())
RETURNING id;

-- name: ListRecentLinearAgentSessionsByIssue :many
-- Sessions on one Linear issue (by its key, e.g. ENG-123) active since $2.
SELECT * FROM linear_agent_session
WHERE linear_issue_identifier = $1
  AND updated_at >= $2
ORDER BY updated_at DESC
LIMIT 5;

-- name: TouchLinearAgentSession :exec
UPDATE linear_agent_session SET updated_at = now() WHERE linear_session_id = $1;

-- name: ReleaseLinearAgentSessionDeliveryResponse :exec
-- Undoes a claim whose answer was not posted (a Stop that stopped nothing),
-- so the run's own outcome still answers the session.
UPDATE linear_agent_session_delivery
SET responded_at = NULL
WHERE webhook_delivery_id = $1;

-- name: GetLinearAgentSessionDelivery :one
SELECT * FROM linear_agent_session_delivery WHERE webhook_delivery_id = $1;
