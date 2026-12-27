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
