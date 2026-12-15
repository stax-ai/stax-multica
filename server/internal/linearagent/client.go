// Package linearagent connects one Linear agent app (an OAuth app installed
// with actor=app) to Multica. Linear sends an AgentSessionEvent when someone
// @mentions the app or delegates an issue to it; the handler routes the event
// to the matching workspace's autopilot and this package posts the outcome
// back into the Linear agent session.
//
// The app authenticates with the client credentials grant, so the server needs
// only the app's client id and secret: there is no per-workspace install and no
// stored token. Access tokens last 30 days; the client fetches a new one shortly
// before expiry or after a 401.
package linearagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	defaultAPIBase = "https://api.linear.app"
	// DefaultScopes are requested with the client credentials grant.
	// app:mentionable puts the app in Linear's @ menu and app:assignable lets
	// people delegate issues to it.
	DefaultScopes = "read,write,comments:create,app:assignable,app:mentionable"
	// tokenRefreshMargin renews the access token this long before it expires.
	tokenRefreshMargin = 24 * time.Hour
)

// Config is the Linear agent app's credentials, read from the environment.
type Config struct {
	ClientID      string
	ClientSecret  string
	WebhookSecret string
	Scopes        string
	// Workspaces, when non-empty, lists the slugs of the only workspaces
	// whose triggers may take Linear sessions. Empty allows every workspace
	// on the deployment.
	Workspaces []string
}

// ConfigFromEnv reads LINEAR_AGENT_CLIENT_ID, LINEAR_AGENT_CLIENT_SECRET,
// LINEAR_AGENT_WEBHOOK_SECRET, the optional LINEAR_AGENT_SCOPES and the
// optional LINEAR_AGENT_WORKSPACES (comma-separated workspace slugs).
func ConfigFromEnv() Config {
	cfg := Config{
		ClientID:      strings.TrimSpace(os.Getenv("LINEAR_AGENT_CLIENT_ID")),
		ClientSecret:  strings.TrimSpace(os.Getenv("LINEAR_AGENT_CLIENT_SECRET")),
		WebhookSecret: strings.TrimSpace(os.Getenv("LINEAR_AGENT_WEBHOOK_SECRET")),
		Scopes:        strings.TrimSpace(os.Getenv("LINEAR_AGENT_SCOPES")),
	}
	if cfg.Scopes == "" {
		cfg.Scopes = DefaultScopes
	}
	for _, slug := range strings.Split(os.Getenv("LINEAR_AGENT_WORKSPACES"), ",") {
		if slug = strings.TrimSpace(slug); slug != "" {
			cfg.Workspaces = append(cfg.Workspaces, slug)
		}
	}
	return cfg
}

// WorkspaceAllowed reports whether a workspace may take Linear sessions.
func (c Config) WorkspaceAllowed(slug string) bool {
	if len(c.Workspaces) == 0 {
		return true
	}
	for _, s := range c.Workspaces {
		if strings.EqualFold(s, slug) {
			return true
		}
	}
	return false
}

// Configured reports whether every credential the integration needs is set.
func (c Config) Configured() bool {
	return c.ClientID != "" && c.ClientSecret != "" && c.WebhookSecret != ""
}

// Client calls Linear's API as the agent app. A nil *Client is disabled.
type Client struct {
	cfg     Config
	apiBase string
	http    *http.Client
	now     func() time.Time

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

// NewClientFromEnv returns nil when the app is not configured.
func NewClientFromEnv() *Client {
	cfg := ConfigFromEnv()
	if !cfg.Configured() {
		return nil
	}
	return NewClient(cfg, defaultAPIBase, nil)
}

// NewClient builds a client against apiBase (tests pass an httptest server).
func NewClient(cfg Config, apiBase string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	if cfg.Scopes == "" {
		cfg.Scopes = DefaultScopes
	}
	return &Client{cfg: cfg, apiBase: strings.TrimRight(apiBase, "/"), http: hc, now: time.Now}
}

// Enabled reports whether the client can be used.
func (c *Client) Enabled() bool { return c != nil }

// WorkspaceAllowed reports whether a workspace may take Linear sessions.
func (c *Client) WorkspaceAllowed(slug string) bool {
	return c != nil && c.cfg.WorkspaceAllowed(slug)
}

// WebhookSecret is the signing secret Linear uses for this app's webhooks.
func (c *Client) WebhookSecret() string {
	if c == nil {
		return ""
	}
	return c.cfg.WebhookSecret
}

// errUnauthorized marks a 401 so the caller can fetch a new token once.
var errUnauthorized = errors.New("linear: unauthorized")

func (c *Client) accessToken(ctx context.Context, force bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !force && c.token != "" && c.now().Before(c.expiresAt.Add(-tokenRefreshMargin)) {
		return c.token, nil
	}
	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	form.Set("scope", c.cfg.Scopes)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(c.cfg.ClientID, c.cfg.ClientSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("linear token request: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode != http.StatusOK {
		// The body can echo request details; keep only the status and the
		// OAuth error code (such as invalid_scope or unauthorized_client).
		var oauthErr struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &oauthErr)
		if code := oauthErrorCode(oauthErr.Error); code != "" {
			return "", fmt.Errorf("linear token request: status %d: %s", resp.StatusCode, code)
		}
		return "", fmt.Errorf("linear token request: status %d", resp.StatusCode)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		return "", errors.New("linear token request: malformed response")
	}
	if tok.ExpiresIn <= 0 {
		tok.ExpiresIn = 86400
	}
	c.token = tok.AccessToken
	c.expiresAt = c.now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	return c.token, nil
}

// oauthErrorCode keeps an OAuth error code only when it looks like one
// (lowercase letters and underscores), so nothing else from the body is
// logged.
func oauthErrorCode(s string) string {
	if s == "" || len(s) > 64 {
		return ""
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && r != '_' {
			return ""
		}
	}
	return s
}

// CheckInstall fetches a fresh app token and reads the app's own user. It
// returns that user's id, which is also the token being usable end to end.
// Fetching a client credentials token is what creates the app's credentials
// in the workspace, so calling this at startup keeps the first webhook from
// waiting on it.
func (c *Client) CheckInstall(ctx context.Context) (string, error) {
	if c == nil {
		return "", errors.New("linear agent app is not configured")
	}
	if _, err := c.accessToken(ctx, true); err != nil {
		return "", err
	}
	var out struct {
		Viewer struct {
			ID string `json:"id"`
		} `json:"viewer"`
	}
	if err := c.graphql(ctx, `query { viewer { id } }`, nil, &out); err != nil {
		return "", err
	}
	return out.Viewer.ID, nil
}

// graphql runs one query, fetching a new token once after a 401.
func (c *Client) graphql(ctx context.Context, query string, vars map[string]any, out any) error {
	if c == nil {
		return errors.New("linear agent app is not configured")
	}
	err := c.graphqlOnce(ctx, query, vars, out, false)
	if errors.Is(err, errUnauthorized) {
		err = c.graphqlOnce(ctx, query, vars, out, true)
	}
	return err
}

func (c *Client) graphqlOnce(ctx context.Context, query string, vars map[string]any, out any, forceToken bool) error {
	token, err := c.accessToken(ctx, forceToken)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase+"/graphql", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("linear graphql: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusUnauthorized {
		return errUnauthorized
	}
	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message    string         `json:"message"`
			Extensions map[string]any `json:"extensions"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return fmt.Errorf("linear graphql: status %d", resp.StatusCode)
	}
	if len(envelope.Errors) > 0 {
		if code, _ := envelope.Errors[0].Extensions["code"].(string); strings.EqualFold(code, "AUTHENTICATION_ERROR") {
			return errUnauthorized
		}
		return fmt.Errorf("linear graphql: %s", envelope.Errors[0].Message)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("linear graphql: status %d", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(envelope.Data, out)
}

// Activity types Linear accepts from an agent.
const (
	ActivityThought     = "thought"
	ActivityAction      = "action"
	ActivityElicitation = "elicitation"
	ActivityResponse    = "response"
	ActivityError       = "error"
)

// maxActivityBody keeps an activity readable and well under Linear's limits.
const maxActivityBody = 12000

// CreateActivity posts a thought, elicitation, response or error with body
// into the agent session. Only thoughts can be ephemeral here.
func (c *Client) CreateActivity(ctx context.Context, sessionID, kind, body string, ephemeral bool) error {
	content := map[string]any{"type": kind, "body": Truncate(body, maxActivityBody)}
	input := map[string]any{"agentSessionId": sessionID, "content": content}
	if ephemeral && (kind == ActivityThought || kind == ActivityAction) {
		input["ephemeral"] = true
	}
	const q = `mutation($input: AgentActivityCreateInput!) { agentActivityCreate(input: $input) { success } }`
	return c.graphql(ctx, q, map[string]any{"input": input}, nil)
}

// AddExternalURL links the session to a page in Multica.
func (c *Client) AddExternalURL(ctx context.Context, sessionID, label, link string) error {
	const q = `mutation($id: String!, $input: AgentSessionUpdateInput!) { agentSessionUpdate(id: $id, input: $input) { success } }`
	input := map[string]any{"addedExternalUrls": []map[string]string{{"label": label, "url": link}}}
	return c.graphql(ctx, q, map[string]any{"id": sessionID, "input": input}, nil)
}

// Issue is the part of a Linear issue the router needs.
type Issue struct {
	ID         string
	Identifier string
	Title      string
	URL        string
	AssigneeID string
	Assignee   string
	DelegateID string
	State      string
	StateType  string
	TeamKey    string
	Labels     []string
}

// GetIssue fetches one issue by id.
func (c *Client) GetIssue(ctx context.Context, id string) (Issue, error) {
	const q = `query($id: String!) { issue(id: $id) {
		id identifier title url
		assignee { id name }
		delegate { id }
		state { name type }
		team { key }
		labels(first: 50) { nodes { name } }
	} }`
	var out struct {
		Issue *struct {
			ID         string `json:"id"`
			Identifier string `json:"identifier"`
			Title      string `json:"title"`
			URL        string `json:"url"`
			Assignee   *struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"assignee"`
			Delegate *struct {
				ID string `json:"id"`
			} `json:"delegate"`
			State *struct {
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"state"`
			Team *struct {
				Key string `json:"key"`
			} `json:"team"`
			Labels struct {
				Nodes []struct {
					Name string `json:"name"`
				} `json:"nodes"`
			} `json:"labels"`
		} `json:"issue"`
	}
	if err := c.graphql(ctx, q, map[string]any{"id": id}, &out); err != nil {
		return Issue{}, err
	}
	if out.Issue == nil {
		return Issue{}, errors.New("linear issue not found")
	}
	is := Issue{ID: out.Issue.ID, Identifier: out.Issue.Identifier, Title: out.Issue.Title, URL: out.Issue.URL}
	if out.Issue.Assignee != nil {
		is.AssigneeID, is.Assignee = out.Issue.Assignee.ID, out.Issue.Assignee.Name
	}
	if out.Issue.Delegate != nil {
		is.DelegateID = out.Issue.Delegate.ID
	}
	if out.Issue.State != nil {
		is.State, is.StateType = out.Issue.State.Name, out.Issue.State.Type
	}
	if out.Issue.Team != nil {
		is.TeamKey = out.Issue.Team.Key
	}
	is.Labels = make([]string, 0, len(out.Issue.Labels.Nodes))
	for _, l := range out.Issue.Labels.Nodes {
		is.Labels = append(is.Labels, l.Name)
	}
	return is, nil
}

// Truncate cuts s to at most max bytes on a rune boundary, marking the cut.
func Truncate(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	const marker = "\n\n…(truncated)"
	cut := max - len(marker)
	if cut < 0 {
		cut = 0
	}
	for cut > 0 && !utf8RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + marker
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }
