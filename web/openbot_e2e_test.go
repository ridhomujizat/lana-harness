package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

func TestOpenBotE2EToolMetaPreservedOnChatViewTrim(t *testing.T) {
	backend := newFakeWebBackend()
	s, cookie, _ := newLoggedInSessionServer(t, backend)
	info := backend.addSession(core.SessionInfo{
		ID: "sess-meta-1", Agent: "lana", Channel: "web", Address: "owner", Workspace: t.TempDir(),
	})
	payload := core.ToolResultPayload{
		V:      core.PayloadVersion,
		CallID: "call-meta-1",
		Status: core.ToolStatusSuccess,
		Output: strings.Repeat("x", chatOutputLimit+120),
		Meta: map[string]any{
			"kind":  "knowledge_search",
			"query": "design tokens",
			"results": []map[string]any{
				{
					"title":   "Design Guide",
					"path":    "wiki/Design Guide.md",
					"snippet": "Use CSS variables for color tokens.",
				},
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	backend.appendEvent(info.ID, core.SessionEvent{Kind: core.KindToolResult, TurnID: "t1", Payload: raw})

	rr := serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/sessions/"+info.ID+"/events?view=chat", "", cookie, ""))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET events status = %d body = %q", rr.Code, rr.Body.String())
	}
	var page struct {
		Events []struct {
			Kind    string         `json:"kind"`
			Payload map[string]any `json:"payload"`
		} `json:"events"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 1 {
		t.Fatalf("got %d events, want 1", len(page.Events))
	}
	ev := page.Events[0].Payload
	if ev["truncated"] != true {
		t.Fatalf("expected truncated=true, got %#v", ev["truncated"])
	}
	meta, ok := ev["meta"].(map[string]any)
	if !ok || meta["kind"] != "knowledge_search" {
		t.Fatalf("expected meta preserved on trimmed chat event, got %#v", ev["meta"])
	}
	results, ok := meta["results"].([]any)
	if !ok || len(results) != 1 {
		t.Fatalf("expected 1 meta result, got %#v", meta["results"])
	}
}

func TestOpenBotE2EQuestionBlockLifecycleAndSingleDestructive(t *testing.T) {
	s, cookie, csrf := newLoggedInSessionServer(t, newFakeWebBackend())
	_, ch, unsubscribe := s.Questions().subscribe("sess-block")
	defer unsubscribe()

	destructive := &core.QuestionBlock{
		Kind:        core.QuestionBlockConfirm,
		Title:       "Delete build cache",
		Body:        "`rm -rf dist`",
		Risk:        "bash",
		Destructive: true,
		Actions: []core.BlockAction{
			{ID: "run", Label: "Execute", Style: "danger", HoldToConfirm: true},
			{ID: "cancel", Label: "Cancel", Style: "secondary"},
		},
	}

	outcomes := make(chan core.QuestionOutcome, 1)
	go func() {
		out, _ := s.Questions().Ask(context.Background(), core.QuestionRequest{
			SessionID: "sess-block",
			CallID:    "c-confirm",
			Block:     destructive,
		})
		outcomes <- out
	}()
	event := nextQuestionEvent(t, ch)
	if event.State != core.QuestionStatePending || event.Block == nil || event.Block.Kind != core.QuestionBlockConfirm {
		t.Fatalf("unexpected block event: %+v", event)
	}

	// Second concurrent destructive confirm on the same session must be rejected.
	_, err := s.Questions().Ask(context.Background(), core.QuestionRequest{
		SessionID: "sess-block",
		CallID:    "c-confirm-2",
		Block:     destructive,
	})
	if !errors.Is(err, errQuestionConfirmOpen) {
		t.Fatalf("second destructive Ask err = %v, want errQuestionConfirmOpen", err)
	}

	// Invalid action_id returns 422.
	bad := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/questions/"+event.RequestID, `{"action_id":"bogus"}`, cookie, csrf))
	if bad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid action status = %d body = %q", bad.Code, bad.Body.String())
	}

	// Valid action_id returns 200 and resolves outcome.
	okResp := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/questions/"+event.RequestID, `{"action_id":"run"}`, cookie, csrf))
	if okResp.Code != http.StatusOK {
		t.Fatalf("valid action status = %d body = %q", okResp.Code, okResp.Body.String())
	}
	outcome := waitQuestionOutcome(t, outcomes)
	if outcome.Status != core.QuestionStatusAnswered || outcome.State != core.QuestionStateAnswered || outcome.ActionID != "run" {
		t.Fatalf("unexpected confirm outcome: %+v", outcome)
	}

	// Frozen: second submission returns 409 question_closed.
	dup := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/questions/"+event.RequestID, `{"action_id":"cancel"}`, cookie, csrf))
	if dup.Code != http.StatusConflict {
		t.Fatalf("duplicate answer status = %d body = %q", dup.Code, dup.Body.String())
	}

	// Form block: required field enforcement + values round-trip.
	formBlock := &core.QuestionBlock{
		Kind:  core.QuestionBlockForm,
		Title: "Deploy target",
		Fields: []core.FormField{
			{ID: "env", Label: "Environment", Type: "select", Required: true, Options: []string{"staging", "prod"}},
			{ID: "note", Label: "Note", Type: "text"},
		},
		Actions: []core.BlockAction{{ID: "deploy", Label: "Deploy", Style: "primary"}},
	}
	formOutcomes := make(chan core.QuestionOutcome, 1)
	go func() {
		out, _ := s.Questions().Ask(context.Background(), core.QuestionRequest{
			SessionID: "sess-block",
			CallID:    "c-form",
			Block:     formBlock,
		})
		formOutcomes <- out
	}()
	formEvent := nextQuestionEvent(t, ch)

	missing := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/questions/"+formEvent.RequestID, `{"action_id":"deploy","values":{"note":"hi"}}`, cookie, csrf))
	if missing.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing required field status = %d body = %q", missing.Code, missing.Body.String())
	}

	validForm := serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/questions/"+formEvent.RequestID, `{"action_id":"deploy","values":{"env":"prod","note":"v0.6.0"}}`, cookie, csrf))
	if validForm.Code != http.StatusOK {
		t.Fatalf("valid form status = %d body = %q", validForm.Code, validForm.Body.String())
	}
	fOut := waitQuestionOutcome(t, formOutcomes)
	if fOut.ActionID != "deploy" || fOut.Values["env"] != "prod" || fOut.Values["note"] != "v0.6.0" {
		t.Fatalf("unexpected form outcome: %+v", fOut)
	}
}

func TestOpenBotE2EQuietTurnEventsServed(t *testing.T) {
	backend := newFakeWebBackend()
	s, cookie, _ := newLoggedInSessionServer(t, backend)
	info := backend.addSession(core.SessionInfo{
		ID: "sess-quiet-1", Agent: "lana", Channel: "web", Address: "owner", Workspace: t.TempDir(),
	})
	startRaw, _ := json.Marshal(core.TurnStart{V: 1, TurnID: "t-quiet", Quiet: true})
	endRaw, _ := json.Marshal(core.TurnEnd{V: 1, TurnID: "t-quiet", Reason: "end_turn", Quiet: true, Hidden: true})
	backend.appendEvent(info.ID, core.SessionEvent{Kind: core.KindTurnStart, TurnID: "t-quiet", Payload: startRaw})
	backend.appendEvent(info.ID, core.SessionEvent{Kind: core.KindTurnEnd, TurnID: "t-quiet", Payload: endRaw})

	rr := serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/sessions/"+info.ID+"/events?view=chat", "", cookie, ""))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET events status = %d body = %q", rr.Code, rr.Body.String())
	}
	var body struct {
		Events []struct {
			Kind    string         `json:"kind"`
			Payload map[string]any `json:"payload"`
		} `json:"events"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Events) != 2 {
		t.Fatalf("got %d events, want 2", len(body.Events))
	}
	if body.Events[0].Payload["quiet"] != true {
		t.Fatalf("turn/start quiet = %#v, want true", body.Events[0].Payload["quiet"])
	}
	if body.Events[1].Payload["quiet"] != true || body.Events[1].Payload["hidden"] != true {
		t.Fatalf("turn/end = %#v, want quiet=true hidden=true", body.Events[1].Payload)
	}
}
