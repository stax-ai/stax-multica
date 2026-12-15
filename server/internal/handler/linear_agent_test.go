package handler

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/linearagent"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const linearAgentTestSecret = "linear-webhook-secret"

// fakeLinearAPI records the activities the integration posts and serves one
// issue whose assignee the test chooses.
type fakeLinearAPI struct {
	mu         sync.Mutex
	failIssue  bool
	assigneeID string
	assignee   string
	activities []map[string]any
	urls       []map[string]any
}

func (f *fakeLinearAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/oauth/token" {
		fmt.Fprint(w, `{"access_token":"tok","expires_in":2591999}`)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	_ = json.Unmarshal(raw, &req)
	switch {
	case strings.Contains(req.Query, "issue(id:") && f.failIssue:
		w.WriteHeader(http.StatusBadGateway)
	case strings.Contains(req.Query, "issue(id:"):
		assignee := "null"
		if f.assigneeID != "" {
			assignee = fmt.Sprintf(`{"id":%q,"name":%q}`, f.assigneeID, f.assignee)
		}
		fmt.Fprintf(w, `{"data":{"issue":{"id":"lin-issue-1","identifier":"ENG-4242","title":"Export breaks","url":"https://linear.app/acme/issue/ENG-4242","assignee":%s,"state":{"name":"Todo","type":"unstarted"},"team":{"key":"ENG"},"labels":{"nodes":[]}}}}`, assignee)
	case strings.Contains(req.Query, "agentActivityCreate"):
		f.activities = append(f.activities, req.Variables["input"].(map[string]any))
		fmt.Fprint(w, `{"data":{"agentActivityCreate":{"success":true}}}`)
	case strings.Contains(req.Query, "agentSessionUpdate"):
		f.urls = append(f.urls, req.Variables["input"].(map[string]any))
		fmt.Fprint(w, `{"data":{"agentSessionUpdate":{"success":true}}}`)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (f *fakeLinearAPI) bodies(kind string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, a := range f.activities {
		c := a["content"].(map[string]any)
		if c["type"] == kind {
			out = append(out, c["body"].(string))
		}
	}
	return out
}

func withFakeLinear(t *testing.T, f *fakeLinearAPI, workspaces ...string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	prev := testHandler.LinearAgent
	testHandler.LinearAgent = linearagent.NewClient(linearagent.Config{
		ClientID: "cid", ClientSecret: "csecret", WebhookSecret: linearAgentTestSecret,
		Workspaces: workspaces,
	}, srv.URL, srv.Client())
	prevBackoff, prevRecheck := linearIssueLookupBackoff, linearStopRecheckDelay
	linearIssueLookupBackoff, linearStopRecheckDelay = time.Millisecond, time.Millisecond
	t.Cleanup(func() {
		testHandler.LinearAgent = prev
		linearIssueLookupBackoff, linearStopRecheckDelay = prevBackoff, prevRecheck
		srv.Close()
	})
}

func linearSessionBody(sessionID, action string) []byte {
	return []byte(fmt.Sprintf(`{"type":"AgentSessionEvent","action":%q,"organizationId":"org","appUserId":"app","webhookTimestamp":%d,"agentSession":{"id":%q,"issueId":"lin-issue-1","creatorId":"lin-requester","issue":{"id":"lin-issue-1","identifier":"ENG-4242","title":"Export breaks","url":"https://linear.app/acme/issue/ENG-4242"}}}`,
		action, time.Now().UnixMilli(), sessionID))
}

// createLinearAgentTrigger makes a run_only autopilot with a linear-agent
// webhook trigger that takes sessions on issues assigned to linearUserID.
func createLinearAgentTrigger(t *testing.T, linearUserID string) (autopilotID, triggerID string) {
	t.Helper()
	agentID := createWebhookTestAgent(t, "Linear session agent "+linearUserID)
	autopilotID = createWebhookTestAutopilot(t, agentID, "active", "run_only")
	return autopilotID, labelLinearAgentTrigger(t, autopilotID, []WebhookEventFilter{{
		Event:      "AgentSessionEvent",
		Actions:    []string{"created", "prompted"},
		Conditions: []WebhookPayloadCondition{{Path: "issue.assigneeId", Op: payloadOpEquals, Value: linearUserID}},
	}})
}

// labelLinearAgentTrigger adds a linear-agent webhook trigger with the given
// filters to an autopilot.
func labelLinearAgentTrigger(t *testing.T, autopilotID string, filters []WebhookEventFilter) string {
	t.Helper()
	trig := createWebhookTriggerWithFilters(t, autopilotID, filters)
	if _, err := testPool.Exec(context.Background(), `UPDATE autopilot_trigger SET label = $2 WHERE id = $1`, trig.ID, LinearAgentTriggerLabel); err != nil {
		t.Fatalf("label trigger: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM linear_agent_session_delivery WHERE workspace_id = $1`, testWorkspaceID)
		testPool.Exec(context.Background(), `DELETE FROM linear_agent_session WHERE workspace_id = $1`, testWorkspaceID)
	})
	return trig.ID
}

func TestLinearAgentWebhook_SignatureAndIgnoredEvents(t *testing.T) {
	withFakeLinear(t, &fakeLinearAPI{})
	post := func(body []byte, sig string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/webhooks/linear-agent", bytes.NewReader(body))
		if sig != "" {
			req.Header.Set(linearagent.SignatureHeader, sig)
		}
		w := httptest.NewRecorder()
		testHandler.HandleLinearAgentWebhook(w, req)
		return w
	}
	body := []byte(fmt.Sprintf(`{"type":"Issue","action":"update","webhookTimestamp":%d}`, time.Now().UnixMilli()))
	if w := post(body, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned: %d", w.Code)
	}
	if w := post(body, hexHMAC("wrong", body)); w.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature: %d", w.Code)
	}
	w := post(body, hexHMAC(linearAgentTestSecret, body))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "ignored") {
		t.Fatalf("other event types are acknowledged and ignored: %d %s", w.Code, w.Body.String())
	}

	testHandler.LinearAgent = nil
	if w := post(body, hexHMAC(linearAgentTestSecret, body)); w.Code != http.StatusNotFound {
		t.Fatalf("unconfigured app must 404, got %d", w.Code)
	}
}

func hexHMAC(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestLinearAgentRoutesSessionByAssignee(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-alex", assignee: "Alex"}
	withFakeLinear(t, fake)
	autopilotID, triggerID := createLinearAgentTrigger(t, "lin-alex")
	_, _ = createLinearAgentTrigger(t, "lin-someone-else")

	body := linearSessionBody("sess-route-1", "created")
	ev, ok, err := linearagent.ParseSessionEvent(body)
	if err != nil || !ok {
		t.Fatalf("parse: %v", err)
	}
	testHandler.processLinearAgentEvent(ctx, ev, body)

	var runs []db.AutopilotRun
	rows, err := testPool.Query(ctx, `SELECT id, autopilot_id, trigger_payload FROM autopilot_run WHERE trigger_id = $1`, triggerID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var r db.AutopilotRun
		if err := rows.Scan(&r.ID, &r.AutopilotID, &r.TriggerPayload); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, r)
	}
	rows.Close()
	if len(runs) != 1 || uuidToString(runs[0].AutopilotID) != autopilotID {
		t.Fatalf("want one run on the matching autopilot, got %d", len(runs))
	}
	if !strings.Contains(string(runs[0].TriggerPayload), `"assigneeId": "lin-alex"`) {
		t.Fatalf("run payload must carry the enriched assignee: %s", runs[0].TriggerPayload)
	}

	var otherRuns int
	if err := testPool.QueryRow(ctx, `
		SELECT count(*) FROM autopilot_run r JOIN autopilot_trigger t ON t.id = r.trigger_id
		WHERE t.label = $1 AND t.id <> $2 AND r.trigger_payload::text LIKE '%sess-route-1%'`,
		LinearAgentTriggerLabel, triggerID).Scan(&otherRuns); err != nil {
		t.Fatal(err)
	}
	if otherRuns != 0 {
		t.Fatalf("a trigger for another assignee must not take the session, got %d runs", otherRuns)
	}

	sess, err := testHandler.Queries.ListRecentLinearAgentSessionsByIssue(ctx, db.ListRecentLinearAgentSessionsByIssueParams{
		LinearIssueIdentifier: "ENG-4242", UpdatedAt: tsAgo(time.Hour),
	})
	if err != nil || len(sess) != 1 || sess[0].LinearSessionID != "sess-route-1" || uuidToString(sess[0].WorkspaceID) != testWorkspaceID {
		t.Fatalf("session row = %+v err=%v", sess, err)
	}
	sds, err := testHandler.Queries.ListLinearAgentSessionDeliveries(ctx, "sess-route-1")
	if err != nil || len(sds) != 1 {
		t.Fatalf("session delivery rows = %+v err=%v", sds, err)
	}
	if run, err := testHandler.Queries.GetAutopilotRunByWebhookDelivery(ctx, sds[0].WebhookDeliveryID); err != nil || run.ID != runs[0].ID {
		t.Fatalf("the session's delivery must be the run's: run=%v err=%v", run.ID, err)
	}

	thoughts := fake.bodies("thought")
	if len(thoughts) < 2 || !strings.HasPrefix(thoughts[len(thoughts)-1], "Started ") {
		t.Fatalf("expected an ack and a started thought, got %q", thoughts)
	}
	if first := fake.activities[0]; first["ephemeral"] != true {
		t.Fatalf("the first activity is the ephemeral ack: %#v", first)
	}

	// Linear retries the same delivery: no second run.
	testHandler.processLinearAgentEvent(ctx, ev, body)
	var count int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM autopilot_run WHERE trigger_id = $1`, triggerID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("retry must reuse the run, got %d runs", count)
	}
}

func TestLinearAgentNoRouteAnswersInLinear(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-nobody", assignee: "Pat"}
	withFakeLinear(t, fake)
	_, triggerID := createLinearAgentTrigger(t, "lin-alex")

	body := linearSessionBody("sess-noroute-1", "created")
	ev, _, _ := linearagent.ParseSessionEvent(body)
	testHandler.processLinearAgentEvent(ctx, ev, body)

	var count int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM autopilot_run WHERE trigger_id = $1`, triggerID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("no run expected, got %d", count)
	}
	resp := fake.bodies("response")
	if len(resp) != 1 || !strings.Contains(resp[0], "assigned to Pat") {
		t.Fatalf("expected a no-route response naming the assignee, got %q", resp)
	}
}

// startLinearSession routes one session event to a trigger for lin-alex and
// returns the admitted run and its autopilot's agent.
func startLinearSession(t *testing.T, fake *fakeLinearAPI, sessionID string) (runID, agentID string) {
	t.Helper()
	ctx := context.Background()
	_, triggerID := createLinearAgentTrigger(t, "lin-alex")
	body := linearSessionBody(sessionID, "created")
	ev, _, _ := linearagent.ParseSessionEvent(body)
	testHandler.processLinearAgentEvent(ctx, ev, body)
	if err := testPool.QueryRow(ctx, `
		SELECT r.id, a.assignee_id FROM autopilot_run r JOIN autopilot a ON a.id = r.autopilot_id
		WHERE r.trigger_id = $1`, triggerID).Scan(&runID, &agentID); err != nil {
		t.Fatalf("load run: %v", err)
	}
	return runID, agentID
}

func newTestRelay() *linearagent.Relay {
	return &linearagent.Relay{Queries: testHandler.Queries, Poster: testHandler.LinearAgent}
}

func TestLinearAgentRelayPostsRunOutcomeOnce(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-alex", assignee: "Alex"}
	withFakeLinear(t, fake)
	runID, agentID := startLinearSession(t, fake, "sess-relay-1")
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"status": "completed", "autopilot_run_id": runID, "runtime_id": testRuntimeID,
		"result": `{"output":"Routed ENG-4242 to the Engineer. Key AKIAIOSFODNN7EXAMPLE"}`,
	})
	if _, err := testPool.Exec(ctx, `UPDATE autopilot_run SET status = 'completed', task_id = $2 WHERE id = $1`, runID, taskID); err != nil {
		t.Fatal(err)
	}

	relay := newTestRelay()
	relay.OnRunDone(ctx, runID, linearagent.RunCompleted)
	relay.OnRunDone(ctx, runID, linearagent.RunCompleted)

	resp := fake.bodies("response")
	if len(resp) != 1 || !strings.HasPrefix(resp[0], "Routed ENG-4242 to the Engineer.") {
		t.Fatalf("expected the run's output once, got %q", resp)
	}
	if strings.Contains(resp[0], "AKIAIOSFODNN7EXAMPLE") {
		t.Fatalf("output must be redacted: %q", resp[0])
	}
}

// A run_only task that fails is never retried (attempt 1 of the default 2),
// so its failure settles the run and must reach Linear.
func TestLinearAgentRelayReportsFailedRun(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-alex", assignee: "Alex"}
	withFakeLinear(t, fake)
	runID, agentID := startLinearSession(t, fake, "sess-relay-fail")
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"status": "failed", "autopilot_run_id": runID, "runtime_id": testRuntimeID,
		"error": "agent crashed with token ghp_" + strings.Repeat("a", 36),
	})
	task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	if task.Attempt >= task.MaxAttempts {
		t.Fatalf("fixture must use default attempts, got %d/%d", task.Attempt, task.MaxAttempts)
	}
	testHandler.AutopilotService.SyncRunFromTask(ctx, task)
	run, err := testHandler.Queries.GetAutopilotRun(ctx, parseUUID(runID))
	if err != nil || run.Status != "failed" {
		t.Fatalf("run must fail with its task: %v %v", run.Status, err)
	}

	newTestRelay().OnRunDone(ctx, runID, linearagent.RunFailed)

	errs := fake.bodies("error")
	if len(errs) != 1 || !strings.Contains(errs[0], "failed") || !strings.Contains(errs[0], "agent crashed") {
		t.Fatalf("expected one failure answer, got %q", errs)
	}
	if strings.Contains(errs[0], "ghp_aaaa") {
		t.Fatalf("errors must be redacted: %q", errs[0])
	}
}

func TestLinearAgentRelayReportsSkippedRun(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-alex", assignee: "Alex"}
	withFakeLinear(t, fake)
	runID, _ := startLinearSession(t, fake, "sess-relay-skip")
	if _, err := testPool.Exec(ctx, `UPDATE autopilot_run SET status = 'skipped', failure_reason = 'runtime offline' WHERE id = $1`, runID); err != nil {
		t.Fatal(err)
	}
	newTestRelay().OnRunDone(ctx, runID, linearagent.RunSkipped)
	errs := fake.bodies("error")
	if len(errs) != 1 || !strings.Contains(errs[0], "did not start: runtime offline") {
		t.Fatalf("expected a skipped answer, got %q", errs)
	}
}

func TestLinearAgentIssueLookupFailureStartsNothing(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{failIssue: true}
	withFakeLinear(t, fake)
	_, triggerID := createLinearAgentTrigger(t, "lin-alex")
	triageID := createWebhookTestAutopilot(t, createWebhookTestAgent(t, "Linear triage agent"), "active", "run_only")
	triageTrigger := labelLinearAgentTrigger(t, triageID, []WebhookEventFilter{{
		Event:      "AgentSessionEvent",
		Conditions: []WebhookPayloadCondition{{Path: "issue.assigned", Op: payloadOpEquals, Value: false}},
	}})

	body := linearSessionBody("sess-lookup-fail", "created")
	ev, _, _ := linearagent.ParseSessionEvent(body)
	testHandler.processLinearAgentEvent(ctx, ev, body)

	var count int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM autopilot_run WHERE trigger_id IN ($1, $2)`, triggerID, triageTrigger).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("an unreadable issue must not be routed (triage would take it), got %d runs", count)
	}
	if errs := fake.bodies("error"); len(errs) != 1 || !strings.Contains(errs[0], "couldn't read this Linear issue") {
		t.Fatalf("expected a lookup error, got %q", errs)
	}
}

func TestLinearAgentSkipsUnconditionedAndDisallowedTriggers(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-alex", assignee: "Alex"}
	withFakeLinear(t, fake)
	catchAllID := createWebhookTestAutopilot(t, createWebhookTestAgent(t, "Linear catch-all agent"), "active", "run_only")
	catchAll := labelLinearAgentTrigger(t, catchAllID, []WebhookEventFilter{{Event: "AgentSessionEvent"}})

	body := linearSessionBody("sess-catchall", "created")
	ev, _, _ := linearagent.ParseSessionEvent(body)
	testHandler.processLinearAgentEvent(ctx, ev, body)
	var count int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM autopilot_run WHERE trigger_id = $1`, catchAll).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("a filter without conditions must not take sessions, got %d runs", count)
	}

	// A conditioned trigger in a workspace outside the allowlist is skipped.
	withFakeLinear(t, fake, "some-other-workspace")
	_, triggerID := createLinearAgentTrigger(t, "lin-alex")
	body = linearSessionBody("sess-disallowed", "created")
	ev, _, _ = linearagent.ParseSessionEvent(body)
	testHandler.processLinearAgentEvent(ctx, ev, body)
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM autopilot_run WHERE trigger_id = $1`, triggerID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("a workspace outside LINEAR_AGENT_WORKSPACES must not take sessions, got %d runs", count)
	}
}

// Stop on a run that was admitted but not dispatched yet fails the run (so
// the delivery worker won't start it) and answers exactly once.
func TestLinearAgentStopUndispatchedRun(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-alex", assignee: "Alex"}
	withFakeLinear(t, fake)
	runID, _ := startLinearSession(t, fake, "sess-stop-pending")

	testHandler.stopLinearAgentSession(ctx, "sess-stop-pending", func(kind, text string) {
		_ = testHandler.LinearAgent.CreateActivity(ctx, "sess-stop-pending", kind, text, false)
	})
	run, err := testHandler.Queries.GetAutopilotRun(ctx, parseUUID(runID))
	if err != nil || run.Status != "failed" {
		t.Fatalf("an undispatched run must be failed on Stop, got %q err=%v", run.Status, err)
	}
	// The run's own outcome event must not answer a second time.
	newTestRelay().OnRunDone(ctx, runID, linearagent.RunFailed)
	if resp, errs := fake.bodies("response"), fake.bodies("error"); len(resp) != 1 || resp[0] != "Stopped." || len(errs) != 0 {
		t.Fatalf("expected exactly one Stopped answer, got responses %q errors %q", resp, errs)
	}
}

// Stop on a running task cancels it and answers once, even when the relay
// sees the run settle afterwards.
func TestLinearAgentStopRunningTask(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-alex", assignee: "Alex"}
	withFakeLinear(t, fake)
	runID, agentID := startLinearSession(t, fake, "sess-stop-running")
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"status": "running", "autopilot_run_id": runID, "runtime_id": testRuntimeID,
	})
	if _, err := testPool.Exec(ctx, `UPDATE autopilot_run SET task_id = $2 WHERE id = $1`, runID, taskID); err != nil {
		t.Fatal(err)
	}

	testHandler.stopLinearAgentSession(ctx, "sess-stop-running", func(kind, text string) {
		_ = testHandler.LinearAgent.CreateActivity(ctx, "sess-stop-running", kind, text, false)
	})
	task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
	if err != nil || task.Status != "cancelled" {
		t.Fatalf("the task must be cancelled, got %q err=%v", task.Status, err)
	}
	newTestRelay().OnRunDone(ctx, runID, linearagent.RunFailed)
	if resp, errs := fake.bodies("response"), fake.bodies("error"); len(resp) != 1 || resp[0] != "Stopped." || len(errs) != 0 {
		t.Fatalf("expected exactly one Stopped answer, got responses %q errors %q", resp, errs)
	}
}

func TestLinearAgentStopWithNothingRunning(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{}
	withFakeLinear(t, fake)
	testHandler.stopLinearAgentSession(ctx, "sess-stop-none", func(kind, text string) {
		_ = testHandler.LinearAgent.CreateActivity(ctx, "sess-stop-none", kind, text, false)
	})
	if resp := fake.bodies("response"); len(resp) != 1 || resp[0] != "Nothing was running for this session." {
		t.Fatalf("got %q", resp)
	}
}

func TestLinearAgentRelayMirrorsAgentComments(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{}
	withFakeLinear(t, fake)
	if _, err := testHandler.Queries.UpsertLinearAgentSession(ctx, db.UpsertLinearAgentSessionParams{
		LinearSessionID: "sess-comment-1", WorkspaceID: parseUUID(testWorkspaceID),
		LinearIssueID: "lin-issue-9", LinearIssueIdentifier: "ENG-9191",
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM linear_agent_session WHERE linear_session_id = 'sess-comment-1'`)
	})
	agentID := createWebhookTestAgent(t, "Engineer (relay test)")
	issueID := dbfx.Issue(t, "ENG-9191: Fix the export")
	other := dbfx.Issue(t, "Bug report: unrelated")

	relay := &linearagent.Relay{Queries: testHandler.Queries, Poster: testHandler.LinearAgent}
	relay.OnAgentComment(ctx, issueID, agentID, "Opened PR #12 with the fix.")
	relay.OnAgentComment(ctx, other, agentID, "Not for Linear.")

	thoughts := fake.bodies("response")
	if len(thoughts) != 1 || !strings.Contains(thoughts[0], "Engineer (relay test)") || !strings.Contains(thoughts[0], "Opened PR #12") {
		t.Fatalf("expected one mirrored comment, got %q", thoughts)
	}
}

func tsAgo(d time.Duration) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: time.Now().Add(-d), Valid: true}
}

// failingPoster fails every post.
type failingPoster struct{ calls int }

func (p *failingPoster) CreateActivity(context.Context, string, string, string, bool) error {
	p.calls++
	return fmt.Errorf("linear unavailable")
}

// A run's answer that can't be posted is retried, then left unclaimed so a
// later settle event can still deliver it.
func TestLinearAgentRelayReleasesClaimWhenPostFails(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-alex", assignee: "Alex"}
	withFakeLinear(t, fake)
	runID, _ := startLinearSession(t, fake, "sess-relay-postfail")
	if _, err := testPool.Exec(ctx, `UPDATE autopilot_run SET status = 'skipped', failure_reason = 'runtime offline' WHERE id = $1`, runID); err != nil {
		t.Fatal(err)
	}
	poster := &failingPoster{}
	relay := &linearagent.Relay{Queries: testHandler.Queries, Poster: poster, Retry: linearagent.Retry{Attempts: 2, Backoff: time.Millisecond}}
	relay.OnRunDone(ctx, runID, linearagent.RunSkipped)
	if poster.calls != 2 {
		t.Fatalf("expected 2 attempts, got %d", poster.calls)
	}
	newTestRelay().OnRunDone(ctx, runID, linearagent.RunSkipped)
	if errs := fake.bodies("error"); len(errs) != 1 {
		t.Fatalf("the released answer must post on the next event, got %q", errs)
	}
}

func TestLinearAgentMirrorSkipsDisallowedWorkspacesAndPrivateProjects(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{}
	withFakeLinear(t, fake)
	if _, err := testHandler.Queries.UpsertLinearAgentSession(ctx, db.UpsertLinearAgentSessionParams{
		LinearSessionID: "sess-mirror-scope", WorkspaceID: parseUUID(testWorkspaceID),
		LinearIssueID: "lin-issue-8", LinearIssueIdentifier: "ENG-8181",
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM linear_agent_session WHERE linear_session_id = 'sess-mirror-scope'`)
	})
	agentID := createWebhookTestAgent(t, "Engineer (mirror scope)")
	public := dbfx.Issue(t, "ENG-8181: Public work")
	privateProject := dbfx.Project(t, "Private mirror project", testutil.Cols{"visibility": "private"})
	private := dbfx.Issue(t, "ENG-8181: Private work", testutil.Cols{"project_id": privateProject})

	denied := &linearagent.Relay{Queries: testHandler.Queries, Poster: testHandler.LinearAgent,
		WorkspaceAllowed: func(string) bool { return false }}
	denied.OnAgentComment(ctx, public, agentID, "From a workspace outside the allowlist.")
	if got := fake.bodies("response"); len(got) != 0 {
		t.Fatalf("a workspace outside the allowlist must not be mirrored, got %q", got)
	}

	newTestRelay().OnAgentComment(ctx, private, agentID, "Private project detail.")
	if got := fake.bodies("response"); len(got) != 0 {
		t.Fatalf("a private project's comments must not be mirrored, got %q", got)
	}

	newTestRelay().OnAgentComment(ctx, public, agentID, "Public progress.")
	if got := fake.bodies("response"); len(got) != 1 || !strings.Contains(got[0], "Public progress.") {
		t.Fatalf("expected the public comment mirrored, got %q", got)
	}
}

// linkRunToIssue turns a session's run into a create_issue-shaped run on a
// new issue whose dispatch chain is root (failed or cancelled) plus,
// optionally, a retry.
func linkRunToIssue(t *testing.T, runID, agentID, status, rootStatus string) (issueID, rootID string) {
	t.Helper()
	issueID = dbfx.Issue(t, "Linear session issue "+runID[:8])
	rootID = dbfx.Task(t, agentID, testutil.Cols{"status": rootStatus, "issue_id": issueID, "runtime_id": testRuntimeID})
	if _, err := testPool.Exec(context.Background(),
		`UPDATE autopilot_run SET status = $2, issue_id = $3, task_id = $4 WHERE id = $1`, runID, status, issueID, rootID); err != nil {
		t.Fatal(err)
	}
	return issueID, rootID
}

func TestLinearAgentRelayUsesRetryOutputForCreateIssueRun(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-alex", assignee: "Alex"}
	withFakeLinear(t, fake)
	runID, agentID := startLinearSession(t, fake, "sess-retry-output")
	issueID, rootID := linkRunToIssue(t, runID, agentID, "completed", "failed")
	dbfx.Task(t, agentID, testutil.Cols{
		"status": "completed", "issue_id": issueID, "runtime_id": testRuntimeID,
		"retry_of_task_id": rootID, "result": `{"output":"Fixed on the retry."}`,
	})

	newTestRelay().OnRunDone(ctx, runID, linearagent.RunCompleted)
	resp := fake.bodies("response")
	if len(resp) != 1 || !strings.HasPrefix(resp[0], "Fixed on the retry.") {
		t.Fatalf("expected the retry's output, got %q", resp)
	}
}

func TestLinearAgentRelayAnswersCancelledCreateIssueTask(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-alex", assignee: "Alex"}
	withFakeLinear(t, fake)
	runID, agentID := startLinearSession(t, fake, "sess-cancel-create")
	_, rootID := linkRunToIssue(t, runID, agentID, "issue_created", "cancelled")

	relay := newTestRelay()
	relay.CancelSettle = time.Millisecond
	relay.OnTaskCancelled(ctx, rootID)
	relay.OnTaskCancelled(ctx, rootID)
	resp := fake.bodies("response")
	if len(resp) != 1 || !strings.Contains(resp[0], "was cancelled in Multica") {
		t.Fatalf("expected one cancelled answer, got %q", resp)
	}
}

// Admission fails at ingress, the delivery stays queued, and the worker then
// finishes it without a run (here: the trigger was turned off meanwhile).
// No run_done fires, so the worker's completion must answer the session.
func TestLinearAgentWorkerGivingUpAnswersSession(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-alex", assignee: "Alex"}
	withFakeLinear(t, fake)
	autopilotID, triggerID := createLinearAgentTrigger(t, "lin-alex")
	delivery, dup, err := testHandler.persistLinearAgentDelivery(ctx, persistDeliveryInput{
		WorkspaceID: parseUUID(testWorkspaceID), AutopilotID: parseUUID(autopilotID), TriggerID: parseUUID(triggerID),
		Provider: "generic", Event: "AgentSessionEvent", DedupeKey: "linear-session:sess-worker-gives-up:created",
		DedupeSource: "linear-agent", SignatureStatus: sigStatusValid, ContentType: "application/json",
		RawBody: linearSessionBody("sess-worker-gives-up", "created"), SelectedHeaders: []byte(`{}`),
	}, "sess-worker-gives-up")
	if err != nil || dup {
		t.Fatalf("persist: dup=%v err=%v", dup, err)
	}
	// Claim this delivery first, ahead of anything else queued.
	if _, err := testPool.Exec(ctx, `UPDATE webhook_delivery SET available_at = '2000-01-01' WHERE id = $1`, delivery.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE autopilot_trigger SET enabled = false WHERE id = $1`, triggerID); err != nil {
		t.Fatal(err)
	}

	if _, err := NewWebhookDeliveryWorker(testHandler).ProcessNext(ctx); err != nil {
		t.Fatalf("process: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(fake.bodies("error")) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	errs := fake.bodies("error")
	if len(errs) != 1 || !strings.Contains(errs[0], "trigger was turned off") {
		t.Fatalf("expected the session told why nothing started, got %q", errs)
	}
}

// Reassigning a queued create_issue task cancels it and enqueues a
// replacement that is not linked as a retry. That is not the run ending:
// nothing is posted until the run settles, and then the replacement's output
// is the answer.
func TestLinearAgentReassignedCreateIssueTaskIsNotCancelled(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-alex", assignee: "Alex"}
	withFakeLinear(t, fake)
	runID, agentID := startLinearSession(t, fake, "sess-reassign")
	issueID, rootID := linkRunToIssue(t, runID, agentID, "issue_created", "cancelled")
	otherAgent := createWebhookTestAgent(t, "Reassigned engineer")
	replacement := dbfx.Task(t, otherAgent, testutil.Cols{"status": "queued", "issue_id": issueID, "runtime_id": testRuntimeID})

	relay := newTestRelay()
	relay.CancelSettle = time.Millisecond
	relay.OnTaskCancelled(ctx, rootID)
	if resp, errs := fake.bodies("response"), fake.bodies("error"); len(resp) != 0 || len(errs) != 0 {
		t.Fatalf("a replaced task must not answer the session, got %q %q", resp, errs)
	}

	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', result = $2 WHERE id = $1`,
		replacement, `{"output":"Done by the reassigned agent."}`); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE autopilot_run SET status = 'completed' WHERE id = $1`, runID); err != nil {
		t.Fatal(err)
	}
	relay.OnRunDone(ctx, runID, linearagent.RunCompleted)
	resp := fake.bodies("response")
	if len(resp) != 1 || !strings.HasPrefix(resp[0], "Done by the reassigned agent.") {
		t.Fatalf("expected the replacement's output once the run settles, got %q", resp)
	}
}

// After a session's final answer, a mirrored comment is a response, so Linear
// doesn't show the session as working again; before it, a thought.
func TestLinearAgentMirrorKindFollowsSessionState(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-alex", assignee: "Alex"}
	withFakeLinear(t, fake)
	runID, agentID := startLinearSession(t, fake, "sess-mirror-kind")
	issueID := dbfx.Issue(t, "ENG-4242: Export breaks")
	before := len(fake.bodies("thought"))

	newTestRelay().OnAgentComment(ctx, issueID, agentID, "Still working.")
	if got := fake.bodies("thought"); len(got) != before+1 || !strings.Contains(got[len(got)-1], "Still working.") {
		t.Fatalf("while an answer is pending a comment is a thought, got %q", got)
	}

	if _, err := testPool.Exec(ctx, `UPDATE autopilot_run SET status = 'completed', result = '{"output":"All done."}' WHERE id = $1`, runID); err != nil {
		t.Fatal(err)
	}
	newTestRelay().OnRunDone(ctx, runID, linearagent.RunCompleted)
	newTestRelay().OnAgentComment(ctx, issueID, agentID, "Opened the PR.")
	resp := fake.bodies("response")
	if len(resp) != 2 || !strings.Contains(resp[1], "Opened the PR.") {
		t.Fatalf("after the answer a comment is a response, got %q", resp)
	}
}
