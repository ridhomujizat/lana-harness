package agentcontrol

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

func startFailureEnv(t *testing.T) (*Service, *fakeCore, Caller, string) {
	t.Helper()
	root := t.TempDir()
	folder := filepath.Join(root, "work")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := newFakeConfig()
	cfg.setAgent("coder", wbConfig([]string{root}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", time.Now())
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	return svc, coreClient, Caller{Agent: "coder", Chat: "ses_1"}, folder
}

func fakeSessionIDs(c *fakeCore) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.sessions))
	for id := range c.sessions {
		out = append(out, id)
	}
	return out
}

func fakeKills(c *fakeCore) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.kills...)
}

// A failed start must not leave a live coding agent behind that is no longer
// counted and cannot be stopped: the Workbench session is stopped.
func TestFailedStartStopsLiveCodingAgent(t *testing.T) {
	ctx := context.Background()

	t.Run("not ready timeout", func(t *testing.T) {
		svc, coreClient, call, folder := startFailureEnv(t)
		coreClient.onCreate = func(_ *fakeCore, fs *fakeSession) {
			fs.screen = PaneScreen{State: "working", Lines: []string{"stuck"}}
		}
		_, err := svc.Start(ctx, call, StartInput{
			Agent: core.WorkbenchAgentClaudeCode, Name: "Stuck", Folder: folder,
			Assignment: "do it", InPlaceQuote: "work in the original folder",
		})
		wantRefusal(t, err, CodeStartFailed)
		if ids := fakeSessionIDs(coreClient); len(ids) != 0 {
			t.Fatalf("live sessions after failed start = %v, want none", ids)
		}
		if kills := fakeKills(coreClient); len(kills) != 1 {
			t.Fatalf("kills after failed start = %v, want the started session stopped", kills)
		}
	})

	t.Run("say failure", func(t *testing.T) {
		svc, coreClient, call, folder := startFailureEnv(t)
		coreClient.sayErr = errors.New("say failed")
		_, err := svc.Start(ctx, call, StartInput{
			Agent: core.WorkbenchAgentClaudeCode, Name: "NoSay", Folder: folder,
			Assignment: "do it", InPlaceQuote: "work in the original folder",
		})
		wantRefusal(t, err, CodeStartFailed)
		if ids := fakeSessionIDs(coreClient); len(ids) != 0 {
			t.Fatalf("live sessions after say failure = %v, want none", ids)
		}
		if kills := fakeKills(coreClient); len(kills) != 1 {
			t.Fatalf("kills after say failure = %v, want the started session stopped", kills)
		}
	})

	t.Run("resume failure", func(t *testing.T) {
		svc, coreClient, call, folder := startFailureEnv(t)
		res := mustStart(t, svc, call, StartInput{
			Agent: core.WorkbenchAgentClaudeCode, Name: "Resume", Folder: folder,
			Assignment: "do it", InPlaceQuote: "work in the original folder",
		})
		if _, err := svc.Stop(ctx, call, res.ID); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		coreClient.onCreate = func(_ *fakeCore, fs *fakeSession) {
			fs.screen = PaneScreen{State: "working", Lines: []string{"stuck"}}
		}
		_, err := svc.Resume(ctx, call, res.ID)
		wantRefusal(t, err, CodeStartFailed)
		if ids := fakeSessionIDs(coreClient); len(ids) != 0 {
			t.Fatalf("live sessions after failed resume = %v, want none", ids)
		}
		if kills := fakeKills(coreClient); len(kills) != 2 {
			t.Fatalf("kills after failed resume = %v, want both sessions stopped", kills)
		}
	})
}
