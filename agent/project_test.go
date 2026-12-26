package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/providers/mock"
)

// projectWorkspaceSession gives h a session under <home>/lana/workspace and
// an AGENTS.md one level up, so the prompt-time chain finds it.
func projectWorkspaceSession(t *testing.T, h *harness, home string) string {
	t.Helper()
	lanaDir := filepath.Join(home, "lana")
	writeRepoFiles(t, lanaDir, map[string]string{"AGENTS.md": "project instructions"})
	info, err := h.store.Create(context.Background(), core.NewSession{Agent: "assistant", Channel: "library", Workspace: filepath.Join(lanaDir, "workspace")})
	if err != nil {
		t.Fatal(err)
	}
	h.info = info
	return lanaDir
}

// REQ-PJ-006: the project hook's section joins the prompt after the
// project-context section.
func TestProjectPromptSectionInPrompt(t *testing.T) {
	home := projectHome(t)
	h := newHarness(t, mock.Script{Responses: []mock.Response{textResponse("ok")}},
		map[string]core.AgentConfig{"assistant": {Provider: "mock", Model: "m"}})
	lanaDir := projectWorkspaceSession(t, h, home)
	h.reg.SetProjectHooks(func(ctx context.Context, info core.SessionInfo) ProjectPrompt {
		if info.ID != h.info.ID {
			t.Errorf("hook info id = %q, want %q", info.ID, h.info.ID)
		}
		if info.Workspace != filepath.Join(lanaDir, "workspace") {
			t.Errorf("hook workspace = %q", info.Workspace)
		}
		return ProjectPrompt{Section: "# Project: alpha\nYou are working in the project \"alpha\"."}
	}, nil)

	h.run(t, "hi")
	prompt := h.systemPrompts(t)[0]
	block := `<project-context path="` + filepath.Join(lanaDir, "AGENTS.md") + `">`
	if !strings.Contains(prompt, block) || !strings.Contains(prompt, "project instructions") {
		t.Fatalf("prompt lacks the project-context block:\n%s", prompt)
	}
	section := "# Project: alpha"
	if !strings.Contains(prompt, section) {
		t.Fatalf("prompt lacks the project section:\n%s", prompt)
	}
	ctxIndex, sectionIndex := strings.Index(prompt, block), strings.Index(prompt, section)
	if ctxIndex < 0 || sectionIndex < ctxIndex {
		t.Fatalf("the project section must follow the project-context block (ctx=%d section=%d):\n%s", ctxIndex, sectionIndex, prompt)
	}
}

// A project's recent work goes into the turn context, not the prompt head, and
// comes again only after it changed.
func TestProjectRecentInTurnContext(t *testing.T) {
	home := projectHome(t)
	h := newHarness(t, mock.Script{Responses: []mock.Response{textResponse("ok"), textResponse("ok"), textResponse("ok")}},
		map[string]core.AgentConfig{"assistant": {Provider: "mock", Model: "m"}})
	projectWorkspaceSession(t, h, home)
	recent := "- task TD-2: running"
	h.reg.SetProjectHooks(func(context.Context, core.SessionInfo) ProjectPrompt {
		return ProjectPrompt{Section: "# Project: alpha", Recent: recent}
	}, nil)

	for _, step := range []struct {
		recent string
		want   bool
	}{{"- task TD-2: running", true}, {"- task TD-2: running", false}, {"- task TD-2: done", true}} {
		recent = step.recent
		h.run(t, "hi")
		if got := strings.Contains(userText(h.lastUserMessage(t)), step.recent); got != step.want {
			t.Fatalf("context has %q = %v, want %v", step.recent, got, step.want)
		}
	}
	if strings.Contains(h.systemPrompts(t)[0], "TD-2") {
		t.Fatal("recent work is in the prompt head")
	}
}

// REQ-PJ-005: the "lana" instructions source drops context-file discovery from
// the prompt and from the per-tool-call tracker.
func TestProjectDisableContextFiles(t *testing.T) {
	home := projectHome(t)
	repo := filepath.Join(home, "repo")
	writeRepoFiles(t, repo, map[string]string{
		"CLAUDE.md": "repo instructions",
		"sub/x.go":  "package sub",
	})
	h := newHarness(t, mock.Script{Responses: []mock.Response{
		readCall("c1", filepath.Join(repo, "sub", "x.go")),
		textResponse("done"),
	}}, map[string]core.AgentConfig{"assistant": {Provider: "mock", Model: "m", Tools: []string{"read_file"}}})
	projectSession(t, h, home)
	h.reg.SetProjectHooks(func(ctx context.Context, info core.SessionInfo) ProjectPrompt {
		return ProjectPrompt{DisableContextFiles: true}
	}, nil)

	if result := h.run(t, "read it"); result.StopReason != "end_turn" {
		t.Fatalf("result = %+v", result)
	}
	prompt := h.systemPrompts(t)[0]
	if strings.Contains(prompt, "repo instructions") || strings.Contains(prompt, "<project-context") || strings.Contains(prompt, "# Project instructions") {
		t.Fatalf("prompt has context files though the project disabled them:\n%s", prompt)
	}
	if out := toolResults(t, h)["c1"].Output; strings.Contains(out, "<project-context") {
		t.Fatalf("tool result got a context-file note though the project disabled it:\n%s", out)
	}
}

// REQ-PJ-007: the attachment root hook changes where owner attachments resolve;
// the file lives under the attach root, not the workspace.
func TestProjectAttachmentRoot(t *testing.T) {
	h := newHarness(t, mock.Script{Responses: []mock.Response{textResponse("ok")}}, attachAgent("deepseek-flash", nil))
	attachRoot := t.TempDir()
	const path = "attachments/2026-11-01/notes.txt"
	writeAttachment(t, attachRoot, path, []byte("hello attachment"))
	h.reg.SetProjectHooks(nil, func(info core.SessionInfo) string { return attachRoot })

	if result := runWithAttachments(t, h, "baca", path); result.StopReason != "end_turn" {
		t.Fatalf("result=%+v", result)
	}
	owner := lastOwnerMessage(t, h)
	blocks := owner.Content[owner.ContextBlocks:]
	if len(blocks) != 2 {
		t.Fatalf("blocks = %d: %+v", len(blocks), blocks)
	}
	b := blocks[1]
	if b.Kind != core.BlockText || !strings.HasPrefix(b.Text, "Attachment "+path+" (") || !strings.Contains(b.Text, "hello attachment") {
		t.Fatalf("attachment block = %q", b.Text)
	}
}

// REQ-PJ-007: an attach root hook that names no directory falls back to the
// session workspace.
func TestProjectAttachmentRootFallsBackToWorkspace(t *testing.T) {
	h := newHarness(t, mock.Script{Responses: []mock.Response{textResponse("ok")}}, attachAgent("deepseek-flash", nil))
	const path = "attachments/2026-11-01/notes.txt"
	writeAttachment(t, h.ws, path, []byte("hello workspace attachment"))
	h.reg.SetProjectHooks(nil, func(info core.SessionInfo) string { return "" })

	if result := runWithAttachments(t, h, "baca", path); result.StopReason != "end_turn" {
		t.Fatalf("result=%+v", result)
	}
	owner := lastOwnerMessage(t, h)
	blocks := owner.Content[owner.ContextBlocks:]
	if len(blocks) != 2 {
		t.Fatalf("blocks = %d: %+v", len(blocks), blocks)
	}
	if b := blocks[1]; b.Kind != core.BlockText || !strings.Contains(b.Text, "hello workspace attachment") {
		t.Fatalf("attachment block = %q", b.Text)
	}
}
