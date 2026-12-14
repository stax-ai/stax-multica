-- Factory floor: a read-only picture of which agent holds which issue right now.

-- name: ListFactoryActiveTasks :many
-- Open issue runs of the workspace's agents, oldest first. Issues in private
-- projects the caller cannot see are left out.
SELECT
    t.id, t.agent_id, t.status, t.created_at, t.started_at,
    i.id AS issue_id, i.number AS issue_number, i.title AS issue_title, i.status AS issue_status
FROM agent_task_queue t
JOIN agent a ON a.id = t.agent_id
JOIN issue i ON i.id = t.issue_id
WHERE a.workspace_id = sqlc.arg('workspace_id')
  AND i.workspace_id = sqlc.arg('workspace_id')
  AND a.archived_at IS NULL
  AND t.status IN ('queued', 'deferred', 'dispatched', 'running', 'waiting_local_directory')
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
ORDER BY t.created_at ASC
LIMIT 500;

-- name: ListFactoryBlockedIssues :many
-- Blocked issues with their latest comment (usually the question that blocked
-- them), longest waiting first.
SELECT
    i.id, i.number, i.title, i.updated_at, i.assignee_type, i.assignee_id,
    COALESCE(c.author_type, '')::text AS comment_author_type, c.author_id AS comment_author_id,
    COALESCE(c.content, '')::text AS comment_content, c.created_at AS comment_created_at
FROM issue i
LEFT JOIN LATERAL (
    SELECT cm.author_type, cm.author_id, cm.content, cm.created_at
    FROM comment cm
    WHERE cm.issue_id = i.id AND cm.deleted_at IS NULL
    ORDER BY cm.created_at DESC
    LIMIT 1
) c ON TRUE
WHERE i.workspace_id = sqlc.arg('workspace_id')
  AND i.status = 'blocked'
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
ORDER BY i.updated_at ASC
LIMIT 50;

-- name: CountFactoryShippedIssues :one
-- Issues an agent worked on that reached a done status since the given time.
SELECT count(*)::int
FROM issue i
LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
WHERE i.workspace_id = sqlc.arg('workspace_id')
  AND (i.status = 'done' OR s.category = 'done')
  AND i.first_executed_at IS NOT NULL
  AND i.updated_at >= sqlc.arg('since')::timestamptz
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])));
