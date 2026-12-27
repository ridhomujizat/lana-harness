package main

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	lana "github.com/ridhomujizat/lana-harness"
	"github.com/ridhomujizat/lana-harness/config"
	"github.com/ridhomujizat/lana-harness/internal/orchestration"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
)

type daemonTestWB struct {
	mu           sync.Mutex
	sessions     map[string]workbench.Session
	typed        []string
	killed       []string
	postTypeGets int
}

func (w *daemonTestWB) List(context.Context) ([]workbench.Session, error) { return nil, nil }
func (w *daemonTestWB) Get(_ context.Context, id string) (workbench.Session, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	s, ok := w.sessions[id]
	if !ok {
		return workbench.Session{}, workbench.ErrNotFound
	}
	// Transition idle -> working -> idle across polls after input was typed!
	if len(w.typed) > 0 && id == "pane-real-1" {
		w.postTypeGets++
		if w.postTypeGets == 1 {
			s.AgentState = "working"
		} else {
			s.AgentState = "idle"
		}
	}
	return s, nil
}
func (w *daemonTestWB) Create(context.Context, workbench.CreateOptions) (workbench.Session, error) {
	return workbench.Session{}, nil
}
func (w *daemonTestWB) Kill(_ context.Context, id string) error {
	w.mu.Lock()
	w.killed = append(w.killed, id)
	w.mu.Unlock()
	return nil
}
func (w *daemonTestWB) Restart(context.Context, string) (workbench.Session, error) {
	return workbench.Session{}, nil
}
func (w *daemonTestWB) SwitchAccount(context.Context, string, string, string) (workbench.Session, error) {
	return workbench.Session{}, nil
}
func (w *daemonTestWB) TypeInput(_ context.Context, _, text string) error {
	w.mu.Lock()
	w.typed = append(w.typed, text)
	w.mu.Unlock()
	return nil
}
func (w *daemonTestWB) Resize(context.Context, string, int, int, int, int) error { return nil }
func (w *daemonTestWB) Layout(context.Context) (json.RawMessage, error)          { return nil, nil }
func (w *daemonTestWB) SetLayout(context.Context, json.RawMessage) error         { return nil }
func (w *daemonTestWB) Attach(context.Context, string, string) (io.ReadWriteCloser, error) {
	return nil, nil
}
func (w *daemonTestWB) Subscribe(context.Context) (<-chan workbench.Event, error) {
	return make(chan workbench.Event), nil
}

// Round 2 Item D: Proves at the real lana.Runtime + daemon wiring level that
// wireDaemonOrchestrationWorkbench connects WorkbenchBackend into all CLI
// executor adapters so orchestrated tasks actually drive and observe real
// Workbench panes (and refuse busy panes).
func TestRound2ItemDDaemonWorkbenchPaneWiring(t *testing.T) {
	ctx := context.Background()
	cfg := "[providers.local]\nkind = \"openai_compat\"\nbase_url = \"http://127.0.0.1:1\"\n\n[agents.assistant]\ntoolset = \"custom\"\nprovider = \"local\"\nmodel = \"m\"\n\n[[routes]]\nchannel = \"library\"\nagent = \"assistant\"\n"
	rt, err := lana.New(ctx, lana.Options{Layers: []config.Layer{{Name: "test", TOML: []byte(cfg)}}})
	if err != nil {
		t.Fatalf("lana.New: %v", err)
	}
	defer func() { _ = rt.Close() }()

	wb := &daemonTestWB{
		sessions: map[string]workbench.Session{
			"pane-real-1": {ID: "pane-real-1", Agent: "claude", AgentState: "idle", Dir: t.TempDir()},
			"pane-busy-2": {ID: "pane-busy-2", Agent: "claude", AgentState: "working", Dir: t.TempDir()},
		},
	}

	// Wire using the exact production daemon function!
	wireDaemonOrchestrationWorkbench(rt, wb)

	orch := rt.Orchestration()
	for _, id := range []string{"claude-code", "codex", "antigravity", "command-code", "dsh"} {
		ad, ok := orch.Adapters().Get(id)
		if !ok {
			t.Fatalf("expected adapter %q registered", id)
		}
		cli, ok := ad.(*orchestration.BuiltinCLIAdapter)
		if !ok || !cli.HasPaneControl() {
			t.Fatalf("adapter %q missing wired WorkbenchPaneControl after wireDaemonOrchestrationWorkbench", id)
		}
	}
	if lanaAd, ok := orch.Adapters().Get("lana"); ok {
		if cli, ok := lanaAd.(*orchestration.BuiltinCLIAdapter); ok && cli.HasPaneControl() {
			t.Fatal("native lana adapter must NOT be given WorkbenchPaneControl")
		}
	}

	// Prove real end-to-end execution through Runtime.Orchestration() calls wb.Get and wb.TypeInput!
	claudeAd, _ := orch.Adapters().Get("claude-code")
	// 1. Busy pane is refused through daemonWorkbenchPaneControl!
	if _, err := claudeAd.Start(ctx, orchestration.ExecutionRequest{
		TaskID: "t-busy", NodeID: "n1", AttemptID: "a-busy", ReuseSessionID: "pane-busy-2", Goal: "Busy test",
	}); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("busy pane through daemonWorkbenchPaneControl expected error, got %v", err)
	}
	// 2. Idle pane dispatches via TypeInput and waits for working -> idle!
	h, err := claudeAd.Start(ctx, orchestration.ExecutionRequest{
		TaskID: "t-idle", NodeID: "n1", AttemptID: "a-idle", ReuseSessionID: "pane-real-1", Goal: "Idle test",
	})
	if err != nil {
		t.Fatalf("idle pane Start through daemon wiring: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	st, err := claudeAd.Wait(waitCtx, h)
	if err != nil || st.State != "completed" {
		t.Fatalf("expected completed after idle->working->idle observation, got st=%+v err=%v", st, err)
	}
	wb.mu.Lock()
	typedLen := len(wb.typed)
	killedLen := len(wb.killed)
	wb.mu.Unlock()
	if typedLen != 1 || killedLen != 0 {
		t.Fatalf("expected 1 TypeInput and 0 Kills, got typed=%d killed=%d", typedLen, killedLen)
	}
}
