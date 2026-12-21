package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

func TestDaemonProviderCopierRoundTripAndRules(t *testing.T) {
	srcHome := t.TempDir()
	dstHome := t.TempDir()

	srcCfg := `
[providers.openrouter-personal]
kind = "openai"
base_url = "https://openrouter.ai/api/v1"
api_key_env = "OPENROUTER_KEY"

[providers.claude-work]
kind = "claude-code"
`
	if err := os.WriteFile(filepath.Join(srcHome, "config.toml"), []byte(srcCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := webfiles.SetSecret(filepath.Join(srcHome, "secrets.env"), "OPENROUTER_KEY", "sk-secret-123"); err != nil {
		t.Fatal(err)
	}

	src := &daemonProviderCopier{home: srcHome}
	dst := &daemonProviderCopier{home: dstHome}

	// Sign-in provider must not be copyable.
	_, _, copyable, err := src.ExportProvider(context.Background(), "claude-work")
	if err != nil || copyable {
		t.Fatalf("claude-work copyable=%v err=%v, want false/nil", copyable, err)
	}

	// API-key provider exports without leaking env var name.
	cfg, key, copyable, err := src.ExportProvider(context.Background(), "openrouter-personal")
	if err != nil || !copyable || key != "sk-secret-123" {
		t.Fatalf("export failed: copyable=%v err=%v", copyable, err)
	}
	if _, hasEnv := cfg["api_key_env"]; hasEnv {
		t.Fatalf("exported config should omit api_key_env: %+v", cfg)
	}

	// First import keeps the original name; second gets -2.
	name1, err := dst.ImportProvider(context.Background(), "openrouter-personal", cfg, key)
	if err != nil || name1 != "openrouter-personal" {
		t.Fatalf("import 1: name=%q err=%v", name1, err)
	}
	name2, err := dst.ImportProvider(context.Background(), "openrouter-personal", cfg, key)
	if err != nil || name2 != "openrouter-personal-2" {
		t.Fatalf("import 2: name=%q err=%v", name2, err)
	}

	// Key must never appear in config.toml.
	dstRaw, err := os.ReadFile(filepath.Join(dstHome, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(dstRaw), "sk-secret-123") {
		t.Fatalf("secret leaked into config.toml:\n%s", dstRaw)
	}

	// Regression: importing must never overwrite an existing secret env var in secrets.env.
	clashHome := t.TempDir()
	if err := webfiles.SetSecret(filepath.Join(clashHome, "secrets.env"), "OPENROUTER_PERSONAL_API_KEY", "existing-local-secret"); err != nil {
		t.Fatal(err)
	}
	clash := &daemonProviderCopier{home: clashHome}
	if _, err := clash.ImportProvider(context.Background(), "openrouter-personal", cfg, key); err != nil {
		t.Fatalf("clash import failed: %v", err)
	}
	secs, err := webfiles.ReadSecrets(filepath.Join(clashHome, "secrets.env"))
	if err != nil {
		t.Fatal(err)
	}
	if secs["OPENROUTER_PERSONAL_API_KEY"] != "existing-local-secret" {
		t.Fatalf("existing local secret was overwritten: %q", secs["OPENROUTER_PERSONAL_API_KEY"])
	}
	if secs["OPENROUTER_PERSONAL_API_KEY_2"] != "sk-secret-123" {
		t.Fatalf("expected copied key in OPENROUTER_PERSONAL_API_KEY_2, got %+v", secs)
	}
}
