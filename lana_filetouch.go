package lana

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/tools/permission"
)

// fileTouchWindow is how long a write/edit keeps a file in use.
const fileTouchWindow = 15 * time.Minute

// fileTouch is the last session that successfully wrote or edited one file.
type fileTouch struct {
	SessionID string
	Agent     string
	Title     string
	Time      time.Time
}

// fileTouchTracker records write/edit tool calls per project and file so a
// second chat of the same project asks the owner before editing the same file
// while the first is running (spec 94, REQ-PJ-053).
type fileTouchTracker struct {
	rt      *Runtime
	mu      sync.Mutex
	touches map[string]map[string]fileTouch
	now     func() time.Time
}

func newFileTouchTracker(rt *Runtime) *fileTouchTracker {
	return &fileTouchTracker{rt: rt, touches: map[string]map[string]fileTouch{}, now: time.Now}
}

func (t *fileTouchTracker) currentTime() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

// toolsPostExecute records a successful write/edit tool call.
func (t *fileTouchTracker) toolsPostExecute(ctx context.Context, in core.ToolsPostExecuteInput, next core.Next[core.ToolsPostExecuteInput, core.ToolOutput]) (core.ToolOutput, error) {
	out, err := next(ctx, in)
	if err == nil && out.Status == core.ToolStatusSuccess {
		t.recordCall(ctx, in.Call)
	}
	return out, err
}

func (t *fileTouchTracker) recordCall(ctx context.Context, call core.ToolCall) {
	if !isTrackedWriteTool(call.Name) || t.rt == nil || t.rt.store == nil {
		return
	}
	info, err := t.rt.store.Info(ctx, call.SessionID)
	if err != nil || info.Project == "" {
		return
	}
	raw := toolInputPath(call.Input)
	if raw == "" {
		return
	}
	t.record(info, trackedFilePath(info.Workspace, raw))
}

func (t *fileTouchTracker) record(info core.SessionInfo, abs string) {
	if info.Project == "" || abs == "" {
		return
	}
	now := t.currentTime()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.touches == nil {
		t.touches = map[string]map[string]fileTouch{}
	}
	byPath := t.touches[info.Project]
	if byPath == nil {
		byPath = map[string]fileTouch{}
		t.touches[info.Project] = byPath
	}
	for path, touch := range byPath {
		if now.Sub(touch.Time) > fileTouchWindow {
			delete(byPath, path)
		}
	}
	byPath[abs] = fileTouch{SessionID: info.ID, Agent: info.Agent, Title: info.Title, Time: now}
}

// CheckFile reports another running session of the same project that touched
// path within the last 15 minutes.
func (t *fileTouchTracker) CheckFile(ctx context.Context, info core.SessionInfo, path string) (permission.FileConflict, bool) {
	if t.rt == nil || info.Project == "" {
		return permission.FileConflict{}, false
	}
	abs := trackedFilePath(info.Workspace, path)
	if abs == "" {
		return permission.FileConflict{}, false
	}
	now := t.currentTime()
	t.mu.Lock()
	touch, ok := t.touches[info.Project][abs]
	t.mu.Unlock()
	if !ok || touch.SessionID == info.ID {
		return permission.FileConflict{}, false
	}
	age := now.Sub(touch.Time)
	if age < 0 {
		age = 0
	}
	if age > fileTouchWindow {
		return permission.FileConflict{}, false
	}
	running := t.rt.TurnActive(touch.SessionID)
	if t.rt.store != nil {
		if other, err := t.rt.store.Info(ctx, touch.SessionID); err == nil {
			if other.Status == "running" {
				running = true
			}
			if other.Agent != "" {
				touch.Agent = other.Agent
			}
			if other.Title != "" {
				touch.Title = other.Title
			}
		}
	}
	if !running {
		return permission.FileConflict{}, false
	}
	return permission.FileConflict{
		SessionID: touch.SessionID,
		Agent:     touch.Agent,
		Title:     touch.Title,
		RelPath:   t.relativePath(info, abs),
		Minutes:   int(age / time.Minute),
	}, true
}

func (t *fileTouchTracker) relativePath(info core.SessionInfo, abs string) string {
	folder := info.Workspace
	if t.rt != nil && t.rt.projects != nil {
		if p, err := t.rt.projects.Get(info.Project); err == nil && p.Folder != "" {
			folder = p.Folder
		}
	}
	if folder == "" {
		return abs
	}
	rel, err := filepath.Rel(filepath.Clean(folder), abs)
	if err != nil {
		return abs
	}
	return filepath.ToSlash(rel)
}

func isTrackedWriteTool(name string) bool {
	return name == "write_file" || name == "edit_file"
}

// toolInputPath returns the path argument of a write/edit tool call.
func toolInputPath(input json.RawMessage) string {
	var value map[string]any
	if len(input) == 0 || json.Unmarshal(input, &value) != nil {
		return ""
	}
	for _, key := range []string{"path", "file_path"} {
		if text, ok := value[key].(string); ok && text != "" {
			return text
		}
	}
	return ""
}

// trackedFilePath turns a tool path into an absolute cleaned path, expanding
// a leading ~ and resolving a relative path against workspace.
func trackedFilePath(workspace, input string) string {
	if input == "" {
		return ""
	}
	path := input
	if strings.HasPrefix(path, "~") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			path = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
		}
	}
	if !filepath.IsAbs(path) {
		if workspace == "" {
			workspace = "."
		}
		path = filepath.Join(workspace, path)
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return filepath.Clean(path)
}
