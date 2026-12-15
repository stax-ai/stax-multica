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

func withFakeLinear(t *testing.T, f *fakeLinearAPI) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	prev := testHandler.LinearAgent
	testHandler.LinearAgent = linearagent.NewClient(linearagent.Config{
		ClientID: "cid", ClientSecret: "csecret", WebhookSecret: linearAgentTestSecret,
	}, srv.URL, srv.Client())
	t.Cleanup(func() {
		testHandler.LinearAgent = prev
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
	trig := createWebhookTriggerWithFilters(t, autopilotID, []WebhookEventFilter{{
		Event:      "AgentSessionEvent",
		Actions:    []string{"created", "prompted"},
		Conditions: []WebhookPayloadCondition{{Path: "issue.assigneeId", Op: payloadOpEquals, Value: linearUserID}},
	}})
	if _, err := testPool.Exec(context.Background(), `UPDATE autopilot_trigger SET label = $2 WHERE id = $1`, trig.ID, LinearAgentTriggerLabel); err != nil {
		t.Fatalf("label trigger: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM linear_agent_session_run WHERE workspace_id = $1`, testWorkspaceID)
		testPool.Exec(context.Background(), `DELETE FROM linear_agent_session WHERE workspace_id = $1`, testWorkspaceID)
	})
	return autopilotID, trig.ID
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
	srs, err := testHandler.Queries.ListLinearAgentSessionRunsForSession(ctx, "sess-route-1")
	if err != nil || len(srs) != 1 || srs[0].AutopilotRunID != runs[0].ID {
		t.Fatalf("session run rows = %+v err=%v", srs, err)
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

func TestLinearAgentRelayPostsRunOutcomeOnce(t *testing.T) {
	ctx := context.Background()
	fake := &fakeLinearAPI{assigneeID: "lin-alex", assignee: "Alex"}
	withFakeLinear(t, fake)
	_, triggerID := createLinearAgentTrigger(t, "lin-alex")

	body := linearSessionBody("sess-relay-1", "created")
	ev, _, _ := linearagent.ParseSessionEvent(body)
	testHandler.processLinearAgentEvent(ctx, ev, body)

	var runID, agentID string
	if err := testPool.QueryRow(ctx, `
		SELECT r.id, a.assignee_id FROM autopilot_run r JOIN autopilot a ON a.id = r.autopilot_id
		WHERE r.trigger_id = $1`, triggerID).Scan(&runID, &agentID); err != nil {
		t.Fatal(err)
	}
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"status": "completed", "autopilot_run_id": runID, "runtime_id": testRuntimeID,
		"result": `{"output":"Routed ENG-4242 to the Engineer."}`,
	})

	relay := &linearagent.Relay{Queries: testHandler.Queries, Poster: testHandler.LinearAgent}
	relay.OnTaskFinished(ctx, taskID, linearagent.TaskCompleted)
	relay.OnTaskFinished(ctx, taskID, linearagent.TaskCompleted)

	resp := fake.bodies("response")
	if len(resp) != 1 || resp[0] != "Routed ENG-4242 to the Engineer." {
		t.Fatalf("expected the run's output once, got %q", resp)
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

	thoughts := fake.bodies("thought")
	if len(thoughts) != 1 || !strings.Contains(thoughts[0], "Engineer (relay test)") || !strings.Contains(thoughts[0], "Opened PR #12") {
		t.Fatalf("expected one mirrored comment, got %q", thoughts)
	}
}

func tsAgo(d time.Duration) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: time.Now().Add(-d), Valid: true}
}
