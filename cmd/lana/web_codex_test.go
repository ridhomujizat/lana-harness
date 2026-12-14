package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/providers/mock"
	"github.com/ridhomujizat/lana-harness/router"
)

// fakeCodexJWT builds a JWT-shaped string whose payload carries claims. The
// signature is never checked.
func fakeCodexJWT(claims map[string]any) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payload, _ := json.Marshal(claims)
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + ".signature"
}

// REQ-CDX-007, REQ-CDX-008: CodexStatus reads the login and plan from a
// temporary auth.json and the windows from the router's stored limits. The
// answer carries no token and no account id.
func TestCodexStatusHasEmailPlanWindowsAndNoToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", filepath.Join(t.TempDir(), "owner-codex"))
	t.Setenv("LANA_HOME", home)
	t.Setenv("LANA_SHARE_HISTORY", "")

	writeLiveConfig(t, home, `
[providers.codex-2]
kind = "codex"
label = "Work"
priority = 5
`)
	accountHome := filepath.Join(home, "codex", "codex-2")
	if err := os.MkdirAll(accountHome, 0o700); err != nil {
		t.Fatal(err)
	}
	access := fakeCodexJWT(map[string]any{"exp": 9999999999})
	refresh := "refresh-secret-value"
	accountID := "acct-secret-id"
	idToken := fakeCodexJWT(map[string]any{
		"email": "second@example.com",
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_plan_type":  "plus",
			"chatgpt_account_id": accountID,
		},
	})
	auth, err := json.Marshal(map[string]any{
		"auth_mode": "chatgpt",
		"tokens": map[string]any{
			"access_token": access, "refresh_token": refresh, "id_token": idToken, "account_id": accountID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(accountHome, "auth.json"), auth, 0o600); err != nil {
		t.Fatal(err)
	}

	rt, _ := liveWebRuntime(t, home, mock.Script{})
	backend := newWebBackend(rt, home, nil, context.Background())

	used := 0.4
	reset := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	rt.Router().UpdateLimits(router.LimitUpdate{
		Provider: "codex-2", Kind: core.CodexKind, At: reset,
		MergeWindows: true,
		Windows:      []router.Window{{Type: "primary", Label: "5h", Utilization: &used, ResetsAt: &reset}},
	})

	status, err := backend.CodexStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Accounts) != 2 || !status.Accounts[0].Builtin || status.Accounts[0].Name != core.CodexProvider {
		t.Fatalf("accounts = %+v", status.Accounts)
	}
	row := status.Accounts[1]
	if row.Name != "codex-2" || !row.SignedIn || row.Email != "second@example.com" || row.Plan != "plus" ||
		row.Label != "Work" || row.Priority != 5 || !row.Pool || row.Home != accountHome {
		t.Fatalf("row = %+v", row)
	}
	if len(row.Windows) != 1 || row.Windows[0].Label != "5h" || row.Windows[0].UsedPercent == nil ||
		*row.Windows[0].UsedPercent != 40 || row.Windows[0].ResetsAt == nil {
		t.Fatalf("windows = %+v", row.Windows)
	}

	body, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{access, refresh, idToken, accountID, "access_token", "refresh_token", "id_token", "account_id"} {
		if strings.Contains(string(body), secret) {
			t.Fatalf("the status body contains %q: %s", secret, body)
		}
	}
}
