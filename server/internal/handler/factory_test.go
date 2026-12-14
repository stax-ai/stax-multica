package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestRequireFactoryFloorReturns404WhenOff(t *testing.T) {
	h := &Handler{}
	withFeatureFlag(t, h, featureflags.FactoryFloor, false)
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { called = true })
	rec := httptest.NewRecorder()
	h.RequireFactoryFloor(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/factory", nil))
	if rec.Code != http.StatusNotFound || called {
		t.Fatalf("flag off: want 404 without the handler, got %d (called=%v)", rec.Code, called)
	}

	withFeatureFlag(t, h, featureflags.FactoryFloor, true)
	rec = httptest.NewRecorder()
	h.RequireFactoryFloor(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/factory", nil))
	if !called {
		t.Fatal("flag on: the wrapped handler did not run")
	}
}

func TestConfigExposesFactoryFloorFlag(t *testing.T) {
	h := &Handler{}
	rec := httptest.NewRecorder()
	h.GetConfig(rec, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	var cfg AppConfig
	if err := json.NewDecoder(rec.Body).Decode(&cfg); err != nil {
		t.Fatal(err)
	}
	if on, published := cfg.FeatureFlags["factory_floor"]; !published || !on {
		t.Fatalf("factory_floor: want published as true by default, got published=%v on=%v", published, on)
	}
}

func TestGetFactory(t *testing.T) {
	if testPool == nil {
		t.Skip("no database")
	}
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	f.WorkspaceID = f.Workspace(t, "Factory", "factory-"+uuid.NewString()[:8], testutil.Cols{"issue_prefix": "FAC"})
	f.Member(t, f.WorkspaceID, testUserID, "owner")
	f.Cleanup(t, `DELETE FROM agent_task_queue WHERE agent_id IN (SELECT id FROM agent WHERE workspace_id = $1)`, f.WorkspaceID)

	runtime := f.Runtime(t, "factory runtime")
	builder := f.Agent(t, "Builder", runtime)
	checker := f.Agent(t, "Checker", runtime)

	building := f.Issue(t, "Build the thing", testutil.Cols{"status": "in_progress"})
	f.Exec(t, `INSERT INTO agent_task_queue (agent_id, issue_id, status, runtime_id, dispatched_at, started_at) VALUES ($1, $2, 'running', $3, now() - interval '2 hours', now() - interval '2 hours')`, builder, building, runtime)
	waiting := f.Issue(t, "Check the thing", testutil.Cols{"status": "in_progress"})
	f.Exec(t, `INSERT INTO agent_task_queue (agent_id, issue_id, status, runtime_id) VALUES ($1, $2, 'queued', $3)`, checker, waiting, runtime)
	finished := f.Issue(t, "Old run", testutil.Cols{"status": "done", "first_executed_at": testutil.Raw("now()")})
	f.Exec(t, `INSERT INTO agent_task_queue (agent_id, issue_id, status, runtime_id, completed_at) VALUES ($1, $2, 'completed', $3, now())`, builder, finished, runtime)

	stuck := f.Issue(t, "Unclear ask", testutil.Cols{"status": "blocked"})
	f.Comment(t, stuck, "Which tenant should this use?", testutil.Cols{"author_type": "agent", "author_id": checker})
	f.Issue(t, "Never touched", testutil.Cols{"status": "done"})

	req := newRequest(http.MethodGet, "/api/factory", nil)
	req.Header.Set("X-Workspace-ID", f.WorkspaceID)
	rec := httptest.NewRecorder()
	testHandler.GetFactory(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GetFactory: %d %s", rec.Code, rec.Body.String())
	}
	var got FactoryResponse
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}

	if len(got.Agents) != 2 || got.Agents[0].Name != "Builder" || got.Agents[1].Name != "Checker" {
		t.Fatalf("agents = %+v, want Builder then Checker", got.Agents)
	}
	if len(got.Tasks) != 2 {
		t.Fatalf("tasks = %+v, want the two open runs", got.Tasks)
	}
	byIssue := map[string]FactoryTask{}
	for _, task := range got.Tasks {
		byIssue[task.Issue.Title] = task
	}
	if b := byIssue["Build the thing"]; b.AgentID != builder || b.State != "working" || !strings.HasPrefix(b.Issue.Identifier, "FAC-") {
		t.Fatalf("running task = %+v", b)
	}
	if c := byIssue["Check the thing"]; c.AgentID != checker || c.State != "waiting" {
		t.Fatalf("queued task = %+v", c)
	}
	if len(got.Blocked) != 1 {
		t.Fatalf("blocked = %+v, want one", got.Blocked)
	}
	if b := got.Blocked[0]; b.Issue.Title != "Unclear ask" || b.Question != "Which tenant should this use?" || b.AskedBy == nil || b.AskedBy.Type != "agent" || b.AskedBy.ID != checker {
		t.Fatalf("blocked item = %+v", b)
	}
	if got.Shipped7d != 1 {
		t.Fatalf("shipped_7d = %d, want 1 (only the issue an agent ran)", got.Shipped7d)
	}
}
