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

-- name: CreateLinearAgentSessionRun :exec
INSERT INTO linear_agent_session_run (autopilot_run_id, linear_session_id, workspace_id)
VALUES ($1, $2, $3)
ON CONFLICT (autopilot_run_id) DO NOTHING;

-- name: ClaimLinearAgentSessionRunResponse :one
-- Marks a run's outcome as posted. Returns no row when the run is not a
-- Linear session run or its outcome was already posted.
UPDATE linear_agent_session_run
SET responded_at = now()
WHERE autopilot_run_id = $1
  AND responded_at IS NULL
RETURNING *;

-- name: ListLinearAgentSessionRunsForSession :many
SELECT * FROM linear_agent_session_run
WHERE linear_session_id = $1
ORDER BY created_at DESC;

-- name: ListRecentLinearAgentSessionsByIssue :many
-- Sessions on one Linear issue (by its key, e.g. ENG-123) active since $2.
SELECT * FROM linear_agent_session
WHERE linear_issue_identifier = $1
  AND updated_at >= $2
ORDER BY updated_at DESC
LIMIT 5;

-- name: TouchLinearAgentSession :exec
UPDATE linear_agent_session SET updated_at = now() WHERE linear_session_id = $1;
