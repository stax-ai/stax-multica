-- name: ReplaceAutopilotRunDispatchTask :execrows
-- Points an open create_issue run at the task that replaced its dispatch
-- attempt (a reassigned or rerun queued task), so lifecycle sync follows the
-- replacement (stax fork). Only an open run still on the replaced chain's
-- recorded root is written.
UPDATE autopilot_run
SET task_id = sqlc.arg('replacement_task_id')
WHERE id = sqlc.arg('id')
  AND status = 'issue_created'
  AND task_id = sqlc.arg('current_task_id');
