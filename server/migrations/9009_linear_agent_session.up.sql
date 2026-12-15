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

-- One row per webhook delivery a session created, written before the
-- delivery's run is admitted so the delivery worker can never start a run the
-- session doesn't know about. responded_at is set once the run's outcome (or
-- a Stop) was posted to Linear, so each delivery gets exactly one answer.
CREATE TABLE IF NOT EXISTS linear_agent_session_delivery (
    webhook_delivery_id UUID PRIMARY KEY,
    linear_session_id TEXT NOT NULL,
    workspace_id UUID NOT NULL,
    responded_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
