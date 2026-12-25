package question

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/core"
)

// Declarative UI block limits (Phase 3).
const (
	MaxBlockBytes        = 64 << 10
	MaxBlockActions      = 4
	MaxBlockQuickReplies = 8
	MaxBlockFields       = 20
	MaxBlockTitleRunes   = 120
	MaxBlockBodyRunes    = 8000
	MaxBlockIDRunes      = 64
	MaxBlockLabelRunes   = 80
	MaxFieldOptions      = 20
	MaxFieldValueRunes   = 4000
	MaxBlockRows         = 10
)

// ErrSecretFieldRejected is returned when a form block tries to collect a secret.
var ErrSecretFieldRejected = errors.New("secret and password fields are not allowed in ask_user form blocks; use secret_request instead")

// ValidateBlock checks a declarative ask_user UI block against size, count,
// secret, and schema rules.
func ValidateBlock(block *core.QuestionBlock) error {
	if block == nil {
		return errors.New("block is required")
	}
	raw, err := json.Marshal(block)
	if err != nil {
		return fmt.Errorf("block cannot be encoded: %w", err)
	}
	if len(raw) > MaxBlockBytes {
		return fmt.Errorf("block spec exceeds %d bytes", MaxBlockBytes)
	}
	if utf8.RuneCountInString(block.Title) > MaxBlockTitleRunes {
		return fmt.Errorf("block.title must be at most %d characters", MaxBlockTitleRunes)
	}
	if utf8.RuneCountInString(block.Body) > MaxBlockBodyRunes {
		return fmt.Errorf("block.body must be at most %d characters", MaxBlockBodyRunes)
	}
	if utf8.RuneCountInString(block.Text) > MaxBlockBodyRunes {
		return fmt.Errorf("block.text must be at most %d characters", MaxBlockBodyRunes)
	}
	if utf8.RuneCountInString(block.Source) > MaxBlockTitleRunes {
		return fmt.Errorf("block.source must be at most %d characters", MaxBlockTitleRunes)
	}
	if len(block.Rows) > MaxBlockRows {
		return fmt.Errorf("block.rows must have at most %d items", MaxBlockRows)
	}
	for i, row := range block.Rows {
		if utf8.RuneCountInString(row.Label) > MaxBlockLabelRunes || utf8.RuneCountInString(row.Value) > MaxFieldValueRunes {
			return fmt.Errorf("block.rows[%d] is too long", i)
		}
	}

	switch block.Kind {
	case core.QuestionBlockConfirm:
		if strings.TrimSpace(block.Title) == "" && strings.TrimSpace(block.Body) == "" {
			return errors.New("confirm block requires title or body")
		}
		if len(block.Actions) < 1 || len(block.Actions) > MaxBlockActions {
			return fmt.Errorf("block.actions must have between 1 and %d items", MaxBlockActions)
		}
	case core.QuestionBlockQuickReplies:
		if len(block.QuickReplies) < 1 || len(block.QuickReplies) > MaxBlockQuickReplies {
			return fmt.Errorf("block.quick_replies must have between 1 and %d items", MaxBlockQuickReplies)
		}
	case core.QuestionBlockForm:
		if len(block.Fields) < 1 || len(block.Fields) > MaxBlockFields {
			return fmt.Errorf("block.fields must have between 1 and %d items", MaxBlockFields)
		}
		if len(block.Actions) > MaxBlockActions {
			return fmt.Errorf("block.actions must have at most %d items", MaxBlockActions)
		}
	default:
		return fmt.Errorf("unsupported block.kind %q (use confirm, quick_replies, or form)", block.Kind)
	}

	if err := validateBlockActions(block.Actions); err != nil {
		return err
	}
	if err := validateQuickReplies(block.QuickReplies); err != nil {
		return err
	}
	if err := validateFormFields(block.Fields); err != nil {
		return err
	}
	return nil
}

func validateBlockActions(actions []core.BlockAction) error {
	if len(actions) > MaxBlockActions {
		return fmt.Errorf("block.actions must have at most %d items", MaxBlockActions)
	}
	seen := make(map[string]bool, len(actions))
	for i, a := range actions {
		prefix := fmt.Sprintf("block.actions[%d]", i)
		id := strings.TrimSpace(a.ID)
		if id == "" || utf8.RuneCountInString(id) > MaxBlockIDRunes {
			return fmt.Errorf("%s.id must be 1 to %d characters", prefix, MaxBlockIDRunes)
		}
		if seen[id] {
			return fmt.Errorf("%s.id %q is duplicated", prefix, id)
		}
		seen[id] = true
		if strings.TrimSpace(a.Label) == "" || utf8.RuneCountInString(a.Label) > MaxBlockLabelRunes {
			return fmt.Errorf("%s.label must be 1 to %d characters", prefix, MaxBlockLabelRunes)
		}
		switch a.Style {
		case "", "primary", "danger", "secondary", "quiet":
		default:
			return fmt.Errorf("%s.style %q is invalid", prefix, a.Style)
		}
	}
	return nil
}

func validateQuickReplies(replies []core.QuickReply) error {
	if len(replies) > MaxBlockQuickReplies {
		return fmt.Errorf("block.quick_replies must have at most %d items", MaxBlockQuickReplies)
	}
	seen := make(map[string]bool, len(replies))
	for i, r := range replies {
		prefix := fmt.Sprintf("block.quick_replies[%d]", i)
		id := strings.TrimSpace(r.ID)
		if id == "" || utf8.RuneCountInString(id) > MaxBlockIDRunes {
			return fmt.Errorf("%s.id must be 1 to %d characters", prefix, MaxBlockIDRunes)
		}
		if seen[id] {
			return fmt.Errorf("%s.id %q is duplicated", prefix, id)
		}
		seen[id] = true
		if strings.TrimSpace(r.Label) == "" || utf8.RuneCountInString(r.Label) > MaxBlockLabelRunes {
			return fmt.Errorf("%s.label must be 1 to %d characters", prefix, MaxBlockLabelRunes)
		}
	}
	return nil
}

func validateFormFields(fields []core.FormField) error {
	if len(fields) > MaxBlockFields {
		return fmt.Errorf("block.fields must have at most %d items", MaxBlockFields)
	}
	seen := make(map[string]bool, len(fields))
	for i, f := range fields {
		prefix := fmt.Sprintf("block.fields[%d]", i)
		id := strings.TrimSpace(f.ID)
		if id == "" || utf8.RuneCountInString(id) > MaxBlockIDRunes {
			return fmt.Errorf("%s.id must be 1 to %d characters", prefix, MaxBlockIDRunes)
		}
		if seen[id] {
			return fmt.Errorf("%s.id %q is duplicated", prefix, id)
		}
		seen[id] = true
		if strings.TrimSpace(f.Label) == "" || utf8.RuneCountInString(f.Label) > MaxBlockLabelRunes {
			return fmt.Errorf("%s.label must be 1 to %d characters", prefix, MaxBlockLabelRunes)
		}
		switch strings.ToLower(strings.TrimSpace(f.Type)) {
		case "secret", "password", "token", "api_key":
			return fmt.Errorf("%s: %w", prefix, ErrSecretFieldRejected)
		case "text", "textarea", "checkbox", "number":
		case "select":
			if len(f.Options) == 0 || len(f.Options) > MaxFieldOptions {
				return fmt.Errorf("%s.options must have between 1 and %d items", prefix, MaxFieldOptions)
			}
		default:
			return fmt.Errorf("%s.type %q is invalid (use text, textarea, select, checkbox, or number)", prefix, f.Type)
		}
	}
	return nil
}

// ValidateBlockAnswer validates an answer submitted against a QuestionBlock.
func ValidateBlockAnswer(block *core.QuestionBlock, actionID string, values map[string]string) error {
	if block == nil {
		return errors.New("block is nil")
	}
	actionID = strings.TrimSpace(actionID)
	switch block.Kind {
	case core.QuestionBlockConfirm:
		if !hasBlockAction(block.Actions, actionID) {
			return fmt.Errorf("unknown action_id %q", actionID)
		}
		return nil
	case core.QuestionBlockQuickReplies:
		for _, r := range block.QuickReplies {
			if r.ID == actionID {
				return nil
			}
		}
		return fmt.Errorf("unknown quick reply action_id %q", actionID)
	case core.QuestionBlockForm:
		if actionID != "" && len(block.Actions) > 0 && !hasBlockAction(block.Actions, actionID) {
			return fmt.Errorf("unknown action_id %q", actionID)
		}
		// Allow cancel/dismiss actions without enforcing required fields.
		if isCancelAction(block.Actions, actionID) {
			return nil
		}
		for _, f := range block.Fields {
			val := values[f.ID]
			if utf8.RuneCountInString(val) > MaxFieldValueRunes {
				return fmt.Errorf("field %q exceeds %d characters", f.ID, MaxFieldValueRunes)
			}
			if f.Required && strings.TrimSpace(val) == "" {
				return fmt.Errorf("field %q is required", f.ID)
			}
			if f.Type == "select" && val != "" && !containsString(f.Options, val) {
				return fmt.Errorf("field %q value %q is not an allowed option", f.ID, val)
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported block.kind %q", block.Kind)
	}
}

// OutcomeState maps a QuestionOutcome to the block lifecycle state.
func OutcomeState(outcome core.QuestionOutcome) string {
	switch outcome.Status {
	case core.QuestionStatusAnswered:
		return core.QuestionStateAnswered
	case core.QuestionStatusUnavailable:
		if outcome.Reason == core.QuestionReasonTimeout {
			return core.QuestionStateExpired
		}
		return core.QuestionStateClosed
	default:
		return core.QuestionStateClosed
	}
}

func hasBlockAction(actions []core.BlockAction, id string) bool {
	if id == "" {
		return false
	}
	for _, a := range actions {
		if a.ID == id {
			return true
		}
	}
	return false
}

func isCancelAction(actions []core.BlockAction, id string) bool {
	if id == "cancel" || id == "dismiss" {
		return true
	}
	for _, a := range actions {
		if a.ID == id && a.Style == "secondary" && (strings.EqualFold(a.Label, "cancel") || strings.EqualFold(a.Label, "close")) {
			return true
		}
	}
	return false
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}
