package workbench

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench/cmdchat"
)

func TestCmdAdapterLookupAndResume(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "work", "project")
	const (
		oldID  = "11111111-1111-1111-1111-111111111111"
		newID  = "ec135693-c64a-414c-b384-8997fa6fdf98"
		openID = "498130f1-7982-456c-9f7f-b2affc0098b9"
	)

	oldPath := cmdchat.TranscriptPath(home, cwd, oldID)
	newPath := cmdchat.TranscriptPath(home, cwd, newID)
	openPath := cmdchat.TranscriptPath(home, cwd, openID)

	writeTestFile(t, oldPath, `{"type":"session","version":3,"id":"`+oldID+`","timestamp":"2026-12-29T16:00:00Z","cwd":"`+cwd+`"}`+"\n")
	writeTestFile(t, newPath, `{"type":"session","version":3,"id":"`+newID+`","timestamp":"2026-12-29T16:34:15Z","cwd":"`+cwd+`"}`+"\n")
	writeTestFile(t, openPath, `{"type":"session","version":3,"id":"`+openID+`","timestamp":"2026-12-29T16:38:05Z","cwd":"`+cwd+`"}`+"\n")
	writeTestFile(t, newPath[:len(newPath)-len(".jsonl")]+".checkpoints.jsonl", `{"type":"checkpoint"}`+"\n")

	base := time.Date(2026, 12, 29, 16, 0, 0, 0, time.UTC)
	chtimes(t, oldPath, base)
	chtimes(t, newPath, base.Add(30*time.Minute))
	chtimes(t, openPath, base.Add(10*time.Minute))

	// Open file takes precedence when the process holds a transcript open.
	prevOpenFiles := openFiles
	openFiles = func(pid int) []string {
		if pid == 77 {
			return []string{openPath}
		}
		return nil
	}
	t.Cleanup(func() { openFiles = prevOpenFiles })

	found, ok := lookupAgentSession(AgentCmd, agentQuery{Home: home, PID: 77, Cwd: cwd, Started: base.Add(20 * time.Minute)})
	if !ok || found.ID != openID || found.Dir != cwd {
		t.Fatalf("open-file lookup = %+v, %v, want %s", found, ok, openID)
	}

	// Without an open transcript fd, lookup finds the newest session >= Started for cwd.
	found, ok = lookupAgentSession(AgentCmd, agentQuery{Home: home, PID: 88, Cwd: cwd, Started: base.Add(20 * time.Minute)})
	if !ok || found.ID != newID || found.Dir != cwd {
		t.Fatalf("folder lookup = %+v, %v, want %s", found, ok, newID)
	}

	line, ok := resumeLine(AgentCmd, newID, "", home, nil)
	if !ok || line != "cmd --resume "+newID {
		t.Fatalf("resumeLine(valid) = %q, %v", line, ok)
	}
	line, ok = resumeLine(AgentCmd, "not-a-uuid; rm -rf /", "", home, nil)
	if !ok || line != "cmd --continue" {
		t.Fatalf("resumeLine(invalid) = %q, %v", line, ok)
	}
}
