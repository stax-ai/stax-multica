package linearagent

import (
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
)

func sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestVerifySignature(t *testing.T) {
	now := time.UnixMilli(1_765_000_000_000)
	body := []byte(fmt.Sprintf(`{"type":"AgentSessionEvent","webhookTimestamp":%d}`, now.UnixMilli()))
	stale := []byte(fmt.Sprintf(`{"type":"AgentSessionEvent","webhookTimestamp":%d}`, now.Add(-2*time.Minute).UnixMilli()))
	noTS := []byte(`{"type":"AgentSessionEvent"}`)
	for _, tc := range []struct {
		name string
		sig  string
		body []byte
		want error
	}{
		{"valid", sign("s3cret", body), body, nil},
		{"missing", "", body, ErrMissingSignature},
		{"wrong secret", sign("other", body), body, ErrInvalidSignature},
		{"not hex", "zz", body, ErrInvalidSignature},
		{"stale", sign("s3cret", stale), stale, ErrStaleWebhook},
		{"no timestamp", sign("s3cret", noTS), noTS, ErrStaleWebhook},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := VerifySignature("s3cret", tc.sig, tc.body, now); got != tc.want {
				t.Fatalf("VerifySignature = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseSessionEvent(t *testing.T) {
	created := []byte(`{"type":"AgentSessionEvent","action":"created","agentSession":{"id":"s1","issueId":"i1","creatorId":"u1","issue":{"id":"i1","identifier":"ENG-7"}}}`)
	ev, ok, err := ParseSessionEvent(created)
	if err != nil || !ok {
		t.Fatalf("parse created: ok=%v err=%v", ok, err)
	}
	if ev.IssueID() != "i1" || ev.IssueIdentifier() != "ENG-7" || ev.CreatorID() != "u1" || ev.IsStop() {
		t.Fatalf("unexpected fields: %+v", ev)
	}
	if ev.DedupeKey() != "linear-session:s1:created" {
		t.Fatalf("dedupe = %q", ev.DedupeKey())
	}

	stop := []byte(`{"type":"AgentSessionEvent","action":"prompted","agentSession":{"id":"s1"},"agentActivity":{"id":"a9","signal":"stop","content":{"type":"prompt","body":"stop"}}}`)
	ev, ok, _ = ParseSessionEvent(stop)
	if !ok || !ev.IsStop() || ev.DedupeKey() != "linear-activity:a9" {
		t.Fatalf("stop event: ok=%v stop=%v dedupe=%q", ok, ev.IsStop(), ev.DedupeKey())
	}

	if _, ok, err := ParseSessionEvent([]byte(`{"type":"Issue","action":"update"}`)); ok || err != nil {
		t.Fatalf("non-session event must be ignored, ok=%v err=%v", ok, err)
	}
	if _, _, err := ParseSessionEvent([]byte(`not json`)); err == nil {
		t.Fatal("invalid json must error")
	}
}

func TestEnrich(t *testing.T) {
	body := []byte(`{"type":"AgentSessionEvent","action":"created","agentSession":{"id":"s1"}}`)
	out, err := Enrich(body, &Issue{ID: "i1", Identifier: "ENG-7", AssigneeID: "u-alex", Assignee: "Alex", Labels: []string{"Bug"}}, "u-requester")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	_ = json.Unmarshal(out, &got)
	issue := got["issue"].(map[string]any)
	if issue["assigneeId"] != "u-alex" || issue["assigned"] != true || issue["identifier"] != "ENG-7" || got["creatorId"] != "u-requester" {
		t.Fatalf("enriched = %s", out)
	}
	if got["agentSession"].(map[string]any)["id"] != "s1" {
		t.Fatal("original payload must be kept")
	}

	out, _ = Enrich(body, &Issue{ID: "i2"}, "")
	_ = json.Unmarshal(out, &got)
	issue = got["issue"].(map[string]any)
	if issue["assigned"] != false {
		t.Fatalf("unassigned issue must have assigned=false: %s", out)
	}
	if _, ok := issue["assigneeId"]; ok {
		t.Fatalf("unassigned issue must not carry assigneeId: %s", out)
	}

	// Only a session with no issue at all is enriched without one: when the
	// session names an issue that can't be read, the ingress stops instead.
	out, _ = Enrich(body, nil, "")
	_ = json.Unmarshal(out, &got)
	if got["issue"].(map[string]any)["assigned"] != false {
		t.Fatalf("a session without an issue must read as unassigned: %s", out)
	}
}

func TestIssueKeyFromTitle(t *testing.T) {
	for title, want := range map[string]string{
		"ENG-1234: Fix the export":  "ENG-1234",
		"  TA2-57 : keep the sort":  "TA2-57",
		"Bug report: export broken": "",
		"eng-12: lowercase":         "",
		"Digest 2026-12-15":         "",
	} {
		if got := IssueKeyFromTitle(title); got != want {
			t.Errorf("IssueKeyFromTitle(%q) = %q, want %q", title, got, want)
		}
	}
}

func TestTaskOutputAndTruncate(t *testing.T) {
	if got := TaskOutput([]byte(`{"output":"  Routed to Engineer.  "}`)); got != "Routed to Engineer." {
		t.Fatalf("output = %q", got)
	}
	if got := TaskOutput([]byte(`{"comment":"from comment"}`)); got != "from comment" {
		t.Fatalf("comment fallback = %q", got)
	}
	if TaskOutput(nil) != "" || TaskOutput([]byte(`nope`)) != "" {
		t.Fatal("empty or invalid result must give empty output")
	}
	long := strings.Repeat("界", 100)
	cut := Truncate(long, 50)
	if len(cut) > 50 || !strings.HasSuffix(cut, "(truncated)") || !utf8Valid(cut) {
		t.Fatalf("bad truncation: %q (%d bytes)", cut, len(cut))
	}
	if Truncate("short", 50) != "short" {
		t.Fatal("short text must be unchanged")
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "�") == s }

// fakeLinear is a minimal stand-in for Linear's token and GraphQL endpoints.
type fakeLinear struct {
	mu          sync.Mutex
	tokens      int
	failNext401 bool
	requests    []map[string]any
	authHeaders []string
}

func (f *fakeLinear) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/oauth/token":
			user, pass, ok := r.BasicAuth()
			_ = r.ParseForm()
			if !ok || user != "cid" || pass != "csecret" || r.Form.Get("grant_type") != "client_credentials" || !strings.Contains(r.Form.Get("scope"), "app:mentionable") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.tokens++
			fmt.Fprintf(w, `{"access_token":"tok-%d","expires_in":2591999}`, f.tokens)
		case "/graphql":
			f.authHeaders = append(f.authHeaders, r.Header.Get("Authorization"))
			if f.failNext401 {
				f.failNext401 = false
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			var req map[string]any
			_ = json.Unmarshal(raw, &req)
			f.requests = append(f.requests, req)
			q, _ := req["query"].(string)
			if strings.Contains(q, "viewer") {
				fmt.Fprint(w, `{"data":{"viewer":{"id":"app-user"}}}`)
				return
			}
			if strings.Contains(q, "issue(id:") {
				fmt.Fprint(w, `{"data":{"issue":{"id":"i1","identifier":"ENG-7","title":"T","url":"https://linear.app/x/issue/ENG-7","assignee":{"id":"u-alex","name":"Alex"},"delegate":{"id":"app"},"state":{"name":"Todo","type":"unstarted"},"team":{"key":"ENG"},"labels":{"nodes":[{"name":"Bug"}]}}}}`)
				return
			}
			fmt.Fprint(w, `{"data":{"ok":{"success":true}}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
}

func TestClientTokenCachingAndRetry(t *testing.T) {
	f := &fakeLinear{}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()
	c := NewClient(Config{ClientID: "cid", ClientSecret: "csecret", WebhookSecret: "w"}, srv.URL, srv.Client())
	ctx := context.Background()

	if err := c.CreateActivity(ctx, "s1", ActivityThought, "hello", true); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateActivity(ctx, "s1", ActivityResponse, "done", true); err != nil {
		t.Fatal(err)
	}
	if f.tokens != 1 {
		t.Fatalf("token fetched %d times, want 1 (cached)", f.tokens)
	}
	in := f.requests[0]["variables"].(map[string]any)["input"].(map[string]any)
	if in["agentSessionId"] != "s1" || in["ephemeral"] != true || in["content"].(map[string]any)["type"] != "thought" {
		t.Fatalf("thought input = %#v", in)
	}
	in = f.requests[1]["variables"].(map[string]any)["input"].(map[string]any)
	if _, ok := in["ephemeral"]; ok {
		t.Fatalf("a response must never be ephemeral: %#v", in)
	}

	// A 401 fetches a new token and retries once.
	f.failNext401 = true
	if err := c.AddExternalURL(ctx, "s1", "Multica", "https://multica.example/x"); err != nil {
		t.Fatal(err)
	}
	if f.tokens != 2 || f.authHeaders[len(f.authHeaders)-1] != "Bearer tok-2" {
		t.Fatalf("expected a fresh token after 401, tokens=%d headers=%v", f.tokens, f.authHeaders)
	}

	is, err := c.GetIssue(ctx, "i1")
	if err != nil {
		t.Fatal(err)
	}
	if is.AssigneeID != "u-alex" || is.Identifier != "ENG-7" || is.TeamKey != "ENG" || len(is.Labels) != 1 || is.DelegateID != "app" {
		t.Fatalf("issue = %+v", is)
	}
}

func TestNilClientIsDisabled(t *testing.T) {
	var c *Client
	if c.Enabled() || c.WebhookSecret() != "" {
		t.Fatal("nil client must be disabled")
	}
	if err := c.CreateActivity(context.Background(), "s", ActivityThought, "x", false); err == nil {
		t.Fatal("nil client must refuse calls")
	}
	if (Config{ClientID: "a", ClientSecret: "b"}).Configured() {
		t.Fatal("config without a webhook secret is not configured")
	}
}

func TestCheckInstallFetchesTokenAndReadsAppUser(t *testing.T) {
	f := &fakeLinear{}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()
	c := NewClient(Config{ClientID: "cid", ClientSecret: "csecret", WebhookSecret: "w"}, srv.URL, nil)
	id, err := c.CheckInstall(context.Background())
	if err != nil || id != "app-user" {
		t.Fatalf("CheckInstall = %q, %v", id, err)
	}
	if f.tokens != 1 {
		t.Fatalf("tokens = %d, want 1", f.tokens)
	}
}

func TestTokenErrorKeepsOnlyTheOAuthCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"invalid_scope","error_description":"scope app:assignable for client cid is not allowed"}`)
	}))
	defer srv.Close()
	c := NewClient(Config{ClientID: "cid", ClientSecret: "csecret", WebhookSecret: "w"}, srv.URL, nil)
	_, err := c.CheckInstall(context.Background())
	if err == nil || err.Error() != "linear token request: status 400: invalid_scope" {
		t.Fatalf("err = %v", err)
	}
}
