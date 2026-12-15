-- Linear agent sessions (stax fork). A Linear agent session (an @mention of,
-- or a delegation to, the Linear agent app) is routed to the autopilots of one
-- workspace. These rows remember where each session went so that run results
-- and agent comments can be posted back into the Linear session.
CREATE TABLE IF NOT EXISTS linear_agent_session (
    linear_session_id TEXT PRIMARY KEY,
    workspace_id UUID NOT NULL,
    linear_issue_id TEXT NOT NULL DEFAULT '',
    linear_issue_identifier TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One row per autopilot run a session started. responded_at is set once the
-- run's outcome was posted to Linear, so a replayed task event posts nothing.
CREATE TABLE IF NOT EXISTS linear_agent_session_run (
    autopilot_run_id UUID PRIMARY KEY,
    linear_session_id TEXT NOT NULL,
    workspace_id UUID NOT NULL,
    responded_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
