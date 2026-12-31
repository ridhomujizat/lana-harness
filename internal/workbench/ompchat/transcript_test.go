package ompchat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

func loadTranscript(t *testing.T, name string) (*Transcript, []claudechat.Item) {
	t.Helper()
	tr := Open(filepath.Join("testdata", "transcripts", name), "/fallback")
	changed, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if !metaChanged {
		t.Fatal("Poll metaChanged = false, want true on first read")
	}
	items, truncated := tr.Snapshot(0)
	if truncated {
		t.Fatal("Snapshot(0) truncated = true")
	}
	if len(changed) != len(items) {
		t.Fatalf("Poll changed %d items, snapshot has %d", len(changed), len(items))
	}
	return tr, items
}

func findTool(t *testing.T, items []claudechat.Item, name string) claudechat.Item {
	t.Helper()
	for _, it := range items {
		if it.Kind == "tool" && it.Name == name {
			return it
		}
	}
	t.Fatalf("tool %q not found in %d items", name, len(items))
	return claudechat.Item{}
}

func TestTranscriptApproval(t *testing.T) {
	tr, items := loadTranscript(t, "approval.jsonl")
	if len(items) != 4 {
		t.Fatalf("items = %d, want 4: %+v", len(items), items)
	}
	if items[0].Kind != "user" || !strings.HasPrefix(items[0].Text, "Use the bash tool to run:") {
		t.Fatalf("item[0] = %+v", items[0])
	}
	if items[1].Kind != "thinking" || !strings.Contains(items[1].Text, "bash command") {
		t.Fatalf("item[1] = %+v", items[1])
	}
	tool := items[2]
	if tool.Kind != "tool" || tool.Name != "bash" || tool.Status != "done" {
		t.Fatalf("tool item = %+v", tool)
	}
	if tool.ToolUseID != "chatcmpl-tool-8ddfd544af3dee29" {
		t.Fatalf("tool use id = %q", tool.ToolUseID)
	}
	if tool.Summary == nil || tool.Summary.Verb != "Bash" ||
		tool.Summary.Target != "echo approved-ok > approval-note.txt && cat approval-note.txt" {
		t.Fatalf("summary = %+v", tool.Summary)
	}
	if !strings.Contains(string(tool.Input), "approved-ok") {
		t.Fatalf("input = %s", tool.Input)
	}
	if tool.Result == nil || tool.Result.Text != "approved-ok" || tool.Result.Lines != 1 || tool.Result.IsError {
		t.Fatalf("result = %+v", tool.Result)
	}
	if items[3].Kind != "assistant" || items[3].Text != "DONE" || items[3].Model != "deepseek-v4.1-flash-uncensored" {
		t.Fatalf("item[3] = %+v", items[3])
	}

	meta := tr.Meta()
	if meta.Model != "fixture/deepseek-v4.1-flash-uncensored" || meta.Effort != "high" || meta.Version != "19.6.0" {
		t.Fatalf("meta = %+v", meta)
	}
	wantCtx := claudechat.Context{Used: 12723, Input: 51, CacheRead: 12672, Output: 4}
	if meta.Context != wantCtx {
		t.Fatalf("context = %+v, want %+v", meta.Context, wantCtx)
	}
	if meta.UnknownLines != 0 {
		t.Fatalf("unknown lines = %d, want 0", meta.UnknownLines)
	}
	sess := tr.Session()
	if sess.ID != "55555555-6666-4777-8888-999999999999" || sess.CWD != "/work" ||
		sess.Model != "fixture/deepseek-v4.1-flash-uncensored" || sess.Version != "19.6.0" {
		t.Fatalf("session = %+v", sess)
	}
	if _, _, ok := tr.ImageBytes("x:0"); ok {
		t.Fatal("ImageBytes = true, want false")
	}
}

func TestTranscriptQuestion(t *testing.T) {
	tr, items := loadTranscript(t, "question.jsonl")
	if len(items) != 4 {
		t.Fatalf("items = %d, want 4: %+v", len(items), items)
	}
	tool := findTool(t, items, "ask")
	if tool.Status != "done" || tool.Summary == nil || tool.Summary.Verb != "Ask" ||
		tool.Summary.Target != "Which color do you choose?" {
		t.Fatalf("ask tool = %+v summary=%+v", tool, tool.Summary)
	}
	if tool.Result == nil || !strings.Contains(tool.Result.Text, `"color": "Green"`) {
		t.Fatalf("ask result = %+v", tool.Result)
	}
	last := items[len(items)-1]
	if last.Kind != "assistant" || last.Text != "You chose **Green**." {
		t.Fatalf("last item = %+v", last)
	}
	meta := tr.Meta()
	wantCtx := claudechat.Context{Used: 12767, Input: 95, CacheRead: 12672, Output: 45}
	if meta.Context != wantCtx || meta.UnknownLines != 0 {
		t.Fatalf("meta = %+v, want context %+v and 0 unknown", meta, wantCtx)
	}
	if tr.Session().ID != "33333333-4444-4555-8666-777777777777" {
		t.Fatalf("session = %+v", tr.Session())
	}
}

func TestTranscriptTools(t *testing.T) {
	tr, items := loadTranscript(t, "tools.jsonl")
	if len(items) != 9 {
		t.Fatalf("items = %d, want 9: %+v", len(items), items)
	}
	write := findTool(t, items, "write")
	if write.Summary == nil || write.Summary.Verb != "Write" || write.Summary.Target != "note.txt" {
		t.Fatalf("write summary = %+v", write.Summary)
	}
	if write.Result == nil || write.Result.Text != "Successfully wrote 5 bytes to note.txt" || write.Status != "done" {
		t.Fatalf("write = %+v result=%+v", write, write.Result)
	}
	read := findTool(t, items, "read")
	if read.Summary == nil || read.Summary.Verb != "Read" || read.Summary.Target != "note.txt" {
		t.Fatalf("read summary = %+v", read.Summary)
	}
	if read.Result == nil || read.Result.Text != "alpha" {
		t.Fatalf("read result = %+v", read.Result)
	}
	edit := findTool(t, items, "edit")
	if edit.Summary == nil || edit.Summary.Verb != "Edit" || edit.Summary.Target != "note.txt" {
		t.Fatalf("edit summary = %+v", edit.Summary)
	}
	if edit.Diff == nil || edit.Diff.Old != "alpha" || edit.Diff.New != "beta" {
		t.Fatalf("edit diff = %+v", edit.Diff)
	}
	if edit.Result == nil || edit.Result.Text != "[note.txt]\n1:beta" {
		t.Fatalf("edit result = %+v", edit.Result)
	}
	grep := findTool(t, items, "grep")
	if grep.Summary == nil || grep.Summary.Verb != "Grep" || grep.Summary.Target != "beta" ||
		grep.Summary.Meta != "note.txt" {
		t.Fatalf("grep summary = %+v", grep.Summary)
	}
	if grep.Result == nil || grep.Result.Text != "*1|beta" {
		t.Fatalf("grep result = %+v", grep.Result)
	}
	last := items[len(items)-1]
	if last.Kind != "assistant" || last.Text != "TOOLS-FINAL-OK" {
		t.Fatalf("last item = %+v", last)
	}
	meta := tr.Meta()
	wantCtx := claudechat.Context{Used: 13111, Input: 183, CacheRead: 12928, Output: 22}
	if meta.Context != wantCtx || meta.UnknownLines != 0 {
		t.Fatalf("meta = %+v, want context %+v", meta, wantCtx)
	}
}

func TestTranscriptSnapshotAndBefore(t *testing.T) {
	_, items := loadTranscript(t, "approval.jsonl")
	tr := Open(filepath.Join("testdata", "transcripts", "approval.jsonl"), "")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	window, truncated := tr.Snapshot(2)
	if len(window) != 2 || !truncated || window[0].ID != items[2].ID || window[1].ID != items[3].ID {
		t.Fatalf("Snapshot(2) = %+v truncated=%v", window, truncated)
	}
	page, more := tr.Before(items[2].ID, 1)
	if len(page) != 1 || !more || page[0].ID != items[1].ID {
		t.Fatalf("Before(item[2], 1) = %+v more=%v", page, more)
	}
	page, more = tr.Before(items[0].ID, 5)
	if len(page) != 0 || more {
		t.Fatalf("Before(item[0], 5) = %+v more=%v", page, more)
	}
}

func TestTranscriptIncrementalAndReplace(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "transcripts", "approval.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	// Split in the middle of the file, leaving a partial line.
	split := len(data) / 2
	if err := os.WriteFile(path, data[:split], 0o644); err != nil {
		t.Fatal(err)
	}
	tr := Open(path, "/work")
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	first, _ := tr.Snapshot(0)
	if len(first) == 0 || len(first) >= 4 {
		t.Fatalf("first partial poll = %d items, want some but not all", len(first))
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(data[split:]); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if _, _, err := tr.Poll(); err != nil {
		t.Fatal(err)
	}
	all, _ := tr.Snapshot(0)
	if len(all) != 4 {
		t.Fatalf("after append = %d items, want 4", len(all))
	}
	// Replacing the file with another shorter session starts over.
	qdata, err := os.ReadFile(filepath.Join("testdata", "transcripts", "question.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, qdata, 0o644); err != nil {
		t.Fatal(err)
	}
	changed, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if !metaChanged || len(changed) != 4 {
		t.Fatalf("replaced poll changed=%d metaChanged=%v, want 4 and true", len(changed), metaChanged)
	}
	if tr.Session().ID != "33333333-4444-4555-8666-777777777777" {
		t.Fatalf("session after replace = %+v", tr.Session())
	}
}

func TestTranscriptMissingFile(t *testing.T) {
	tr := Open(filepath.Join(t.TempDir(), "none.jsonl"), "/work")
	changed, metaChanged, err := tr.Poll()
	if err != nil || len(changed) != 0 || metaChanged {
		t.Fatalf("Poll missing = %v %v %v", changed, metaChanged, err)
	}
}
