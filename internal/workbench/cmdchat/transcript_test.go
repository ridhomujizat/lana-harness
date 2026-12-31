package cmdchat

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
)

const fixtureCwd = "/work/project"

func idsOf(items []claudechat.Item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.ID
	}
	return out
}

func TestTranscriptBasicFixture(t *testing.T) {
	tr := Open(filepath.Join("testdata", "transcripts", "transcript-basic.jsonl"), fixtureCwd)
	items, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if !metaChanged {
		t.Fatal("metaChanged = false, want true")
	}

	wantIDs := []string{
		"57c4d484:0",
		"c43303dc:0",
		"c43303dc:1",
		"817eb71c:0",
		"3df494fc:0",
		"6f1bbbaa:0",
		"6f1bbbaa:1",
		"99c58385:0",
	}
	if got := idsOf(items); !reflect.DeepEqual(got, wantIDs) {
		t.Fatalf("item IDs = %v, want %v", got, wantIDs)
	}

	if items[0].Kind != "user" || !strings.HasPrefix(items[0].Text, "Use the shell_command tool") {
		t.Errorf("items[0] = %+v", items[0])
	}
	if items[1].Kind != "thinking" || !strings.Contains(items[1].Text, "touch ready.txt") {
		t.Errorf("items[1] = %+v", items[1])
	}
	shellTool := items[2]
	if shellTool.Kind != "tool" || shellTool.Name != "shell_command" || shellTool.Status != "done" {
		t.Errorf("shellTool = %+v", shellTool)
	}
	if shellTool.Summary == nil || shellTool.Summary.Verb != "Exec" || shellTool.Summary.Target != "touch ready.txt" {
		t.Errorf("shellTool.Summary = %+v", shellTool.Summary)
	}
	if shellTool.Result == nil || shellTool.Result.Text != "(no output)" || shellTool.Result.IsError {
		t.Errorf("shellTool.Result = %+v", shellTool.Result)
	}

	writeTool := items[6]
	if writeTool.Kind != "tool" || writeTool.Name != "write_file" || writeTool.Status != "done" {
		t.Errorf("writeTool = %+v", writeTool)
	}
	if writeTool.Summary == nil || writeTool.Summary.Verb != "Write" || writeTool.Summary.Target != "hello.txt" || writeTool.Summary.Meta != "+1" {
		t.Errorf("writeTool.Summary = %+v", writeTool.Summary)
	}
	if writeTool.Diff == nil || writeTool.Diff.Old != "" || writeTool.Diff.New != "hello" {
		t.Errorf("writeTool.Diff = %+v", writeTool.Diff)
	}

	if items[7].Kind != "assistant" || items[7].Text != `Created hello.txt containing "hello".` || items[7].Model != "deepseek/deepseek-v4.1-flash" {
		t.Errorf("items[7] = %+v", items[7])
	}

	meta := tr.Meta()
	if meta.Model != "deepseek/deepseek-v4.1-flash" || meta.Effort != "max" || meta.UnknownLines != 0 {
		t.Errorf("Meta = %+v", meta)
	}
	wantCtx := claudechat.Context{Used: 18318, CacheRead: 18176, Input: 18318 - 18176, Output: 9}
	if meta.Context != wantCtx {
		t.Errorf("Meta.Context = %+v, want %+v", meta.Context, wantCtx)
	}

	// Snapshot and Before pagination.
	tail, truncated := tr.Snapshot(3)
	if !truncated || !reflect.DeepEqual(idsOf(tail), wantIDs[len(wantIDs)-3:]) {
		t.Errorf("Snapshot(3) = %v, truncated=%v", idsOf(tail), truncated)
	}
	before, more := tr.Before("6f1bbbaa:0", 2)
	if !more || !reflect.DeepEqual(idsOf(before), []string{"817eb71c:0", "3df494fc:0"}) {
		t.Errorf("Before = %v, more=%v", idsOf(before), more)
	}
}

func TestTranscriptQuestionFixture(t *testing.T) {
	tr := Open(filepath.Join("testdata", "transcripts", "transcript-question.jsonl"), fixtureCwd)
	items, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	wantIDs := []string{"4541b906:0", "0e1d981a:0", "0e1d981a:1", "c7dc9441:0"}
	if got := idsOf(items); !reflect.DeepEqual(got, wantIDs) {
		t.Fatalf("item IDs = %v, want %v", got, wantIDs)
	}
	q := items[2]
	if q.Kind != "question" || !q.Answered || !strings.HasPrefix(q.Answer, "Which color do you want to pick? → Red") {
		t.Fatalf("question item = %+v", q)
	}
	if len(q.Questions) != 1 || q.Questions[0].Header != "Color choice" || len(q.Questions[0].Options) != 2 {
		t.Fatalf("Questions = %+v", q.Questions)
	}
	if items[3].Kind != "assistant" || items[3].Text != "You picked Red." {
		t.Errorf("items[3] = %+v", items[3])
	}
	if tr.Meta().UnknownLines != 0 {
		t.Errorf("UnknownLines = %d, want 0", tr.Meta().UnknownLines)
	}
}

func TestTranscriptIncrementalPartialResetAndV3Entries(t *testing.T) {
	path := filepath.Join(t.TempDir(), testIDA+".jsonl")
	tr := Open(path, fixtureCwd)

	// Missing file is not an error.
	if items, metaChanged, err := tr.Poll(); err != nil || len(items) != 0 || metaChanged {
		t.Fatalf("missing Poll = %v, %v, %v", items, metaChanged, err)
	}

	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	b64 := base64.StdEncoding.EncodeToString(pngBytes)

	part1 := strings.Join([]string{
		`{"type":"session","version":3,"id":"` + testIDA + `","timestamp":"2026-12-29T17:00:00Z","cwd":"/work/project"}`,
		`{"type":"message","id":"m1","timestamp":"2026-12-29T17:00:01Z","message":{"role":"user","content":[{"type":"text","text":"hidden skill prompt"}],"meta":{"isMeta":true}}}`,
		`{"type":"message","id":"m2","timestamp":"2026-12-29T17:00:02Z","message":{"role":"user","content":[{"type":"text","text":"Check this screenshot"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + b64 + `"}}]}}`,
		`{"type":"message","id":"m3","timestamp":"2026-12-29T17:00:03Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"edit_file","input":{"file_path":"/work/project/a.go","old_string":"old","new_string":"new1\nnew2"}}]}}`,
	}, "\n") + "\n"
	partial := `{"type":"message","id":"m4","timestamp":"2026-12-29T17:00:04Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","is_error":true,"content":"failed to edit"}]}}`

	if err := os.WriteFile(path, []byte(part1+partial), 0o644); err != nil {
		t.Fatal(err)
	}

	items, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("Poll 1: %v", err)
	}
	// m1 (isMeta) is skipped; m2 (user + image) and m3 (running edit_file) are returned; partial m4 waits.
	if got := idsOf(items); !reflect.DeepEqual(got, []string{"m2:0", "m3:0"}) {
		t.Fatalf("Poll 1 IDs = %v", got)
	}
	if len(items[0].Images) != 1 || items[0].Images[0].Ref != "m2:1" || items[0].Images[0].MediaType != "image/png" {
		t.Fatalf("user Images = %+v", items[0].Images)
	}
	media, rawImg, ok := tr.ImageBytes("m2:1")
	if !ok || media != "image/png" || !reflect.DeepEqual(rawImg, pngBytes) {
		t.Fatalf("ImageBytes = %q, %v, %v", media, rawImg, ok)
	}
	if items[1].Status != "running" || items[1].Summary.Verb != "Edit" || items[1].Summary.Target != "a.go" || items[1].Summary.Meta != "+2 −1" {
		t.Fatalf("running edit tool = %+v (summary=%+v)", items[1], items[1].Summary)
	}

	// Finish m4 and append V3 entries (model_change, effort_change, compaction, custom_message, session_info).
	more := "\n" + strings.Join([]string{
		`{"type":"model_change","id":"mc1","timestamp":"2026-12-29T17:00:05Z","model":"anthropic/claude-sonnet-4-5"}`,
		`{"type":"effort_change","id":"ec1","timestamp":"2026-12-29T17:00:05Z","effort":"high"}`,
		`{"type":"compaction","id":"cmp1","timestamp":"2026-12-29T17:00:06Z","summary":"summary text"}`,
		`{"type":"custom_message","id":"cm_hidden","timestamp":"2026-12-29T17:00:07Z","display":false,"content":"hidden"}`,
		`{"type":"custom_message","id":"cm_shown","timestamp":"2026-12-29T17:00:07Z","display":true,"content":"mod note"}`,
		`{"type":"session_info","id":"si1","timestamp":"2026-12-29T17:00:08Z","name":"Fix bug"}`,
	}, "\n") + "\n"
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(more); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	delta, metaChanged, err := tr.Poll()
	if err != nil {
		t.Fatalf("Poll 2: %v", err)
	}
	if !metaChanged {
		t.Fatal("Poll 2 metaChanged = false, want true")
	}
	if got := idsOf(delta); !reflect.DeepEqual(got, []string{"m3:0", "cmp1", "cm_shown"}) {
		t.Fatalf("Poll 2 delta IDs = %v", got)
	}
	if delta[0].Status != "error" || delta[0].Result == nil || !delta[0].Result.IsError || delta[0].Result.Text != "failed to edit" {
		t.Errorf("updated tool = %+v (result=%+v)", delta[0], delta[0].Result)
	}
	if delta[1].Kind != "divider" || delta[1].Text != "Conversation compacted" {
		t.Errorf("compaction divider = %+v", delta[1])
	}
	if delta[2].Kind != "user" || delta[2].Text != "mod note" {
		t.Errorf("custom_message = %+v", delta[2])
	}
	meta := tr.Meta()
	if meta.Model != "anthropic/claude-sonnet-4-5" || meta.Effort != "high" || meta.UnknownLines != 0 {
		t.Errorf("Meta after V3 entries = %+v", meta)
	}

	// File replacement / truncation resets and re-reads cleanly.
	resetBody := `{"type":"session","version":3,"id":"` + testIDA + `","timestamp":"2026-12-29T18:00:00Z","cwd":"/work/project"}` + "\n" +
		`{"type":"message","id":"fresh","timestamp":"2026-12-29T18:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Fresh start"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(resetBody), 0o644); err != nil {
		t.Fatal(err)
	}
	resetItems, _, err := tr.Poll()
	if err != nil {
		t.Fatalf("Poll after reset: %v", err)
	}
	if got := idsOf(resetItems); !reflect.DeepEqual(got, []string{"fresh:0"}) {
		t.Fatalf("items after reset = %v", got)
	}
}
