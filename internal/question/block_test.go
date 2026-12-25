package question

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/store/memstore"
)

func TestValidateBlockLimits(t *testing.T) {
	// Valid confirm block.
	confirm := &core.QuestionBlock{
		Kind:        core.QuestionBlockConfirm,
		Title:       "Delete file?",
		Body:        "rm -rf build/",
		Risk:        "bash",
		Destructive: true,
		Actions: []core.BlockAction{
			{ID: "confirm", Label: "Delete", Style: "danger", HoldToConfirm: true},
			{ID: "cancel", Label: "Cancel", Style: "secondary"},
		},
	}
	if err := ValidateBlock(confirm); err != nil {
		t.Fatalf("valid confirm rejected: %v", err)
	}
	if !confirm.IsDestructive() {
		t.Fatal("confirm block should be destructive")
	}

	// Oversized spec (> 64 KB).
	huge := &core.QuestionBlock{
		Kind:    core.QuestionBlockConfirm,
		Title:   "Big",
		Body:    strings.Repeat("a", MaxBlockBytes+10),
		Actions: []core.BlockAction{{ID: "ok", Label: "OK"}},
	}
	if err := ValidateBlock(huge); err == nil {
		t.Fatal("expected oversized block to fail")
	}

	// Too many actions (> 4).
	manyActions := &core.QuestionBlock{
		Kind:  core.QuestionBlockConfirm,
		Title: "Actions",
		Actions: []core.BlockAction{
			{ID: "a1", Label: "1"},
			{ID: "a2", Label: "2"},
			{ID: "a3", Label: "3"},
			{ID: "a4", Label: "4"},
			{ID: "a5", Label: "5"},
		},
	}
	if err := ValidateBlock(manyActions); err == nil {
		t.Fatal("expected > 4 actions to fail")
	}

	// Too many quick replies (> 8).
	replies := make([]core.QuickReply, MaxBlockQuickReplies+1)
	for i := range replies {
		replies[i] = core.QuickReply{ID: strings.Repeat("r", i+1), Label: "Option"}
	}
	if err := ValidateBlock(&core.QuestionBlock{Kind: core.QuestionBlockQuickReplies, QuickReplies: replies}); err == nil {
		t.Fatal("expected > 8 quick replies to fail")
	}

	// Too many form fields (> 20).
	fields := make([]core.FormField, MaxBlockFields+1)
	for i := range fields {
		fields[i] = core.FormField{ID: strings.Repeat("f", i+1), Label: "Field", Type: "text"}
	}
	if err := ValidateBlock(&core.QuestionBlock{Kind: core.QuestionBlockForm, Fields: fields}); err == nil {
		t.Fatal("expected > 20 form fields to fail")
	}
}

func TestValidateBlockRejectsSecretFields(t *testing.T) {
	for _, fieldType := range []string{"secret", "password", "token", "api_key"} {
		block := &core.QuestionBlock{
			Kind: core.QuestionBlockForm,
			Fields: []core.FormField{
				{ID: "key", Label: "API Key", Type: fieldType},
			},
		}
		err := ValidateBlock(block)
		if !errors.Is(err, ErrSecretFieldRejected) {
			t.Fatalf("type=%s err=%v, want ErrSecretFieldRejected", fieldType, err)
		}
	}
}

func TestBlockStateTransitionsAndSingleOpenRequest(t *testing.T) {
	ms := memstore.New()
	info, err := ms.Create(context.Background(), core.NewSession{Agent: "a", Channel: "web", Address: "u", Workspace: "/tmp"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	hooks := core.NewHooks()
	hooks.QuestionAsk.SetDefault(func(ctx context.Context, req core.QuestionRequest) (core.QuestionOutcome, error) {
		close(entered)
		<-release
		return core.QuestionOutcome{
			Status:   core.QuestionStatusAnswered,
			ActionID: "confirm",
			Values:   map[string]string{"env": "prod"},
		}, nil
	})
	svc := New(ms, hooks)
	svc.Timeout = 5 * time.Second

	block := &core.QuestionBlock{
		Kind:  core.QuestionBlockForm,
		Title: "Deploy",
		Fields: []core.FormField{
			{ID: "env", Label: "Env", Type: "select", Required: true, Options: []string{"staging", "prod"}},
		},
		Actions: []core.BlockAction{{ID: "confirm", Label: "Deploy", Style: "danger", HoldToConfirm: true}},
	}

	done := make(chan core.QuestionOutcome, 1)
	go func() {
		out, askErr := svc.Ask(context.Background(), core.QuestionRequest{
			SessionID: info.ID,
			TurnID:    "t1",
			CallID:    "c1",
			Block:     block,
		})
		if askErr != nil {
			t.Errorf("first Ask failed: %v", askErr)
		}
		done <- out
	}()

	<-entered

	// Second open request on the same session must fail with ErrBusy.
	_, err = svc.Ask(context.Background(), core.QuestionRequest{
		SessionID: info.ID,
		TurnID:    "t1",
		CallID:    "c2",
		Block:     block,
	})
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("second Ask err = %v, want ErrBusy", err)
	}

	close(release)
	outcome := <-done
	if outcome.Status != core.QuestionStatusAnswered || outcome.State != core.QuestionStateAnswered || outcome.ActionID != "confirm" {
		t.Fatalf("unexpected outcome: %+v", outcome)
	}
	if OutcomeState(core.QuestionOutcome{Status: core.QuestionStatusUnavailable, Reason: core.QuestionReasonTimeout}) != core.QuestionStateExpired {
		t.Fatal("timeout outcome must transition to expired")
	}
	if OutcomeState(core.QuestionOutcome{Status: core.QuestionStatusUnavailable, Reason: core.QuestionReasonCancelled}) != core.QuestionStateClosed {
		t.Fatal("cancelled outcome must transition to closed")
	}
}

// A channel without blocks answers the questions that came with the block; a
// question answer that fits no option is still refused.
func TestBlockAnsweredThroughItsQuestions(t *testing.T) {
	st := memstore.New()
	info, err := st.Create(context.Background(), core.NewSession{Agent: "a", Channel: "telegram", Address: "u", Workspace: "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	picked := "Allow once"
	hooks := core.NewHooks()
	hooks.QuestionAsk.SetDefault(func(_ context.Context, req core.QuestionRequest) (core.QuestionOutcome, error) {
		return core.QuestionOutcome{Status: core.QuestionStatusAnswered, Answers: []core.QuestionAnswer{{Question: req.Questions[0].Text, Selected: []string{picked}}}}, nil
	})
	svc := New(st, hooks)
	ask := func() core.QuestionOutcome {
		out, err := svc.Ask(context.Background(), core.QuestionRequest{
			SessionID: info.ID, TurnID: "t", CallID: "c",
			Block:     &core.QuestionBlock{Kind: core.QuestionBlockConfirm, Title: "Send?", Actions: []core.BlockAction{{ID: "yes", Label: "Allow once"}}},
			Questions: []core.Question{{Text: "Send?", Options: []core.QuestionOption{{Label: "Allow once"}, {Label: "No"}}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := ask(); out.Status != core.QuestionStatusAnswered || out.Answers[0].Selected[0] != "Allow once" {
		t.Fatalf("outcome = %+v", out)
	}
	picked = "Something else"
	if out := ask(); out.Status != core.QuestionStatusUnavailable {
		t.Fatalf("outcome = %+v", out)
	}
}
