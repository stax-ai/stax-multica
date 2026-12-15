package linearagent

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"
)

// SignatureHeader carries hex(HMAC-SHA256(raw body, webhook secret)).
const SignatureHeader = "Linear-Signature"

// maxWebhookAge bounds how old a signed delivery may be (replay protection).
const maxWebhookAge = 60 * time.Second

var (
	ErrMissingSignature = errors.New("missing Linear-Signature")
	ErrInvalidSignature = errors.New("invalid Linear-Signature")
	ErrStaleWebhook     = errors.New("webhook timestamp outside the allowed window")
)

// VerifySignature checks the signature over the raw body and the signed
// webhookTimestamp (milliseconds) inside it.
func VerifySignature(secret, signature string, body []byte, now time.Time) error {
	signature = strings.TrimSpace(signature)
	if signature == "" {
		return ErrMissingSignature
	}
	want, err := hex.DecodeString(signature)
	if err != nil {
		return ErrInvalidSignature
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	if !hmac.Equal(mac.Sum(nil), want) {
		return ErrInvalidSignature
	}
	var ts struct {
		WebhookTimestamp float64 `json:"webhookTimestamp"`
	}
	if err := json.Unmarshal(body, &ts); err != nil || ts.WebhookTimestamp <= 0 {
		return ErrStaleWebhook
	}
	age := time.Duration(math.Abs(float64(now.UnixMilli())-ts.WebhookTimestamp)) * time.Millisecond
	if age > maxWebhookAge {
		return ErrStaleWebhook
	}
	return nil
}

// Event actions Linear sends with an AgentSessionEvent.
const (
	EventTypeAgentSession = "AgentSessionEvent"
	ActionCreated         = "created"
	ActionPrompted        = "prompted"
	SignalStop            = "stop"
)

// SessionEvent is the part of an AgentSessionEvent webhook the router reads.
type SessionEvent struct {
	Type           string `json:"type"`
	Action         string `json:"action"`
	OrganizationID string `json:"organizationId"`
	AppUserID      string `json:"appUserId"`
	AgentSession   struct {
		ID        string `json:"id"`
		IssueID   string `json:"issueId"`
		CreatorID string `json:"creatorId"`
		Creator   *struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"creator"`
		Issue *struct {
			ID         string `json:"id"`
			Identifier string `json:"identifier"`
			Title      string `json:"title"`
			URL        string `json:"url"`
		} `json:"issue"`
	} `json:"agentSession"`
	AgentActivity *struct {
		ID      string         `json:"id"`
		Signal  string         `json:"signal"`
		Content map[string]any `json:"content"`
	} `json:"agentActivity"`
}

// ParseSessionEvent decodes a webhook body. ok is false for any other type.
func ParseSessionEvent(body []byte) (SessionEvent, bool, error) {
	var ev SessionEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		return SessionEvent{}, false, err
	}
	if ev.Type != EventTypeAgentSession || ev.AgentSession.ID == "" {
		return ev, false, nil
	}
	return ev, true, nil
}

// IssueID is the Linear issue the session is on, if any.
func (e SessionEvent) IssueID() string {
	if e.AgentSession.IssueID != "" {
		return e.AgentSession.IssueID
	}
	if e.AgentSession.Issue != nil {
		return e.AgentSession.Issue.ID
	}
	return ""
}

// IssueIdentifier is the issue's key (ENG-123) from the payload, if present.
func (e SessionEvent) IssueIdentifier() string {
	if e.AgentSession.Issue != nil {
		return e.AgentSession.Issue.Identifier
	}
	return ""
}

// CreatorID is the Linear user who started the session.
func (e SessionEvent) CreatorID() string {
	if e.AgentSession.CreatorID != "" {
		return e.AgentSession.CreatorID
	}
	if e.AgentSession.Creator != nil {
		return e.AgentSession.Creator.ID
	}
	return ""
}

// IsStop reports a prompted event that asks the agent to stop.
func (e SessionEvent) IsStop() bool {
	return e.Action == ActionPrompted && e.AgentActivity != nil && e.AgentActivity.Signal == SignalStop
}

// DedupeKey identifies one delivery: Linear retries reuse the same session
// (created) or activity (prompted) id.
func (e SessionEvent) DedupeKey() string {
	if e.Action == ActionPrompted && e.AgentActivity != nil && e.AgentActivity.ID != "" {
		return "linear-activity:" + e.AgentActivity.ID
	}
	return "linear-session:" + e.AgentSession.ID + ":" + e.Action
}

// Enrich adds an "issue" object with the live assignee, state and labels to
// the raw payload, so autopilot event filters can route on them (Linear's
// AgentSessionEvent payload does not carry the assignee). "assigned" is false
// when the issue has no assignee, which lets a triage workspace match
// unassigned issues with an equals condition.
func Enrich(body []byte, is *Issue, creatorID string) (json.RawMessage, error) {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	issue := map[string]any{"assigned": false}
	if is != nil {
		issue = map[string]any{
			"id":         is.ID,
			"identifier": is.Identifier,
			"title":      is.Title,
			"url":        is.URL,
			"assigned":   is.AssigneeID != "",
			"state":      is.State,
			"stateType":  is.StateType,
			"teamKey":    is.TeamKey,
			"labels":     is.Labels,
		}
		if is.AssigneeID != "" {
			issue["assigneeId"] = is.AssigneeID
			issue["assigneeName"] = is.Assignee
		}
	}
	payload["issue"] = issue
	if creatorID != "" {
		payload["creatorId"] = creatorID
	}
	return json.Marshal(payload)
}
