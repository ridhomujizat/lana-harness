package lana

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/orchestration"
	"github.com/ridhomujizat/lana-harness/runtime/antigravity"
)

func TestOrchestrationNamedAccountLaunch(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	home := filepath.Join(dir, "account with spaces")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	rt := newTestRuntime(t, "http://127.0.0.1:1", func(cfg string) string {
		return cfg + fmt.Sprintf("\n[providers.agy_work]\nkind = \"antigravity\"\nhome = %q\n", home)
	})
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte(`#!/bin/sh
printf '%s|%s' "$HOME" "$SSH_CONNECTION"
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("SSH_CONNECTION", "")
	if err := os.Unsetenv("SSH_CONNECTION"); err != nil {
		t.Fatal(err)
	}
	ad, _ := rt.Orchestration().Adapters().Get("antigravity")
	h, err := ad.Start(ctx, orchestration.ExecutionRequest{AttemptID: "attempt", Role: orchestration.RoleWorker, AccountRef: "agy_work", WorktreePath: dir})
	if err != nil {
		t.Fatal(err)
	}
	status, err := ad.Wait(ctx, h)
	if err != nil || status.State != "completed" || status.Summary != home+"|"+antigravity.FileTokenStorageEnvValue {
		t.Fatalf("status=%+v err=%v", status, err)
	}
}

// A built-in account that the owner switched off or took out of the pool is not
// offered to a task, and a Codex account keeps its place.
func TestOrchestrationBuiltinAccountSettings(t *testing.T) {
	rt := newTestRuntime(t, "http://127.0.0.1:1", func(cfg string) string {
		return cfg + "\n[providers.claude-code]\nkind = \"claude-code\"\ndisabled = true\n\n[providers.antigravity]\nkind = \"antigravity\"\npool = false\n\n[providers.codex_work]\nkind = \"codex\"\npriority = 7\n"
	})
	cat := &runtimeOrchestrationCatalog{rt: rt}
	get := func(executor, ref string) orchestration.CatalogAccount {
		t.Helper()
		for _, a := range cat.AccountsForExecutor(t.Context(), executor) {
			if a.Ref == ref {
				return a
			}
		}
		t.Fatalf("%s has no account %s", executor, ref)
		return orchestration.CatalogAccount{}
	}
	if a := get("claude-code", "claude-code"); !a.Disabled || a.SignedIn {
		t.Errorf("claude-code %+v", a)
	}
	if a := get("antigravity", "antigravity"); a.InPool || a.Disabled {
		t.Errorf("antigravity %+v", a)
	}
	if a := get("codex", "codex_work"); a.Priority != 7 || !a.InPool {
		t.Errorf("codex_work %+v", a)
	}
	if a := get("codex", "codex"); a.Priority != 0 || !a.InPool {
		t.Errorf("codex %+v", a)
	}
}
