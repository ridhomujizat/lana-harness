package livechat

import (
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

func TestCodexThisOnceTrustDialog(t *testing.T) {
	d := &claudechat.Dialog{Kind: "dialog", Title: "Trust this folder?", Options: []claudechat.DialogOption{
		{Key: "1", Label: "Trust and continue"},
		{Key: "2", Label: "Back to Agent Command Center"},
	}}
	if key, ok := ThisOnce("codex", d); !ok || key != "1" {
		t.Fatalf("ThisOnce(trust) = %q, %v, want 1, true", key, ok)
	}
	if key, ok := ThisOnce("codex", &claudechat.Dialog{Kind: "dialog", Options: []claudechat.DialogOption{{Key: "1", Label: "Allow always"}}}); ok || key != "" {
		t.Fatalf("ThisOnce(other) = %q, %v, want false", key, ok)
	}
}
