CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_linear_agent_session_issue_identifier ON linear_agent_session (linear_issue_identifier, updated_at DESC);
