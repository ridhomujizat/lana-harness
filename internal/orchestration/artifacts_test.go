package orchestration

import (
	"archive/zip"
	"bytes"
	"cmp"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func (g *graphRun) act(t *testing.T, id string, req TaskActionRequest) (Task, error) {
	t.Helper()
	return g.PerformTaskAction(t.Context(), g.scope, id, "owner", req)
}

func (g *graphRun) mustAct(t *testing.T, id string, req TaskActionRequest) Task {
	t.Helper()
	task, err := g.act(t, id, req)
	if err != nil {
		t.Fatalf("%s: %v", req.Action, err)
	}
	return task
}

func (g *graphRun) open(t *testing.T, id, artifact string) string {
	t.Helper()
	f, err := g.OpenArtifact(t.Context(), g.scope, id, artifact)
	if err != nil {
		t.Fatalf("open %s: %v", artifact, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func versionsOf(task Task, name string) (out []Artifact) {
	for _, a := range task.Artifacts {
		if a.Name == name && a.Kind != KindOriginal {
			out = append(out, a)
		}
	}
	return out
}

func codeOf(err error) string {
	var ce *CodedError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

func outputs(names ...string) string {
	var parts []string
	for _, n := range names {
		parts = append(parts, `{"name":"`+n+`","path":"`+n+`"}`)
	}
	return report(`{"outcome":"done","outputs":[` + strings.Join(parts, ",") + `]}`)
}

func input(from, to, name string) PlanEdge {
	return PlanEdge{From: from, To: to, Kind: EdgeInput, ArtifactName: name}
}

func scoped(n PlanNode, paths ...string) PlanNode {
	n.ScopePaths = paths
	return n
}

// videoRun is a video made in a folder without Git. The owner looks at a
// preview before the task ends.
func videoRun(t *testing.T, failRender bool) (g *graphRun, dir string) {
	t.Helper()
	dir = t.TempDir()
	in := func(r ExecutionRequest, name string) string {
		b, err := os.ReadFile(filepath.Join(r.WorktreePath, name))
		if err != nil {
			t.Errorf("%s cannot read %s: %v", r.NodeID, name, err)
		}
		return string(b)
	}
	g = newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		out := func(name, text string) { write(t, filepath.Join(r.WorktreePath, name), text) }
		done := func(names ...string) (ExecutionStatus, error) {
			return ExecutionStatus{State: "completed", Summary: outputs(names...)}, nil
		}
		switch r.NodeID {
		case "research":
			out("research.md", "facts")
			return done("research.md")
		case "script":
			out("script/lines.md", "one two "+in(r, "research.md"))
			out("script/shots.md", "a cat, a dog")
			return done("script/lines.md", "script/shots.md")
		case "narration":
			out("audio/voice.wav", "voice of "+in(r, "script/lines.md"))
			return done("audio/voice.wav")
		case "visuals":
			out("shots/1.png", "picture of "+in(r, "script/shots.md"))
			return done("shots/1.png")
		case "subtitles":
			out("subs/video.srt", "text of "+in(r, "audio/voice.wav"))
			return done("subs/video.srt")
		}
		if failRender && try == 1 {
			out("out/video.mp4", "half")
			return ExecutionStatus{State: "failed", Error: "the encoder stopped"}, nil
		}
		out("out/video.mp4", strings.Join([]string{in(r, "shots/1.png"), in(r, "audio/voice.wav"), in(r, "subs/video.srt")}, " + "))
		return done("out/video.mp4")
	})
	render := scoped(workStep("render", "visuals", "narration", "subtitles"), "out/")
	render.Checks = []StageGate{{ID: "look", Name: "Look at the preview", Kind: "human_approval", Required: true}}
	g.startIn(t, dir, []PlanNode{
		scoped(workStep("research"), "research.md"), scoped(workStep("script", "research"), "script/"),
		scoped(workStep("narration", "script"), "audio/"), scoped(workStep("visuals", "script"), "shots/"),
		scoped(workStep("subtitles", "narration"), "subs/"), render,
	}, input("research", "script", "research.md"), input("script", "narration", "script/lines.md"), input("script", "visuals", "script/shots.md"),
		input("narration", "subtitles", "audio/voice.wav"), input("visuals", "render", "shots/1.png"), input("narration", "render", "audio/voice.wav"), input("subtitles", "render", "subs/video.srt"))
	return g, dir
}

func (g *graphRun) wantRuns(t *testing.T, want map[string]int) {
	t.Helper()
	for id, n := range want {
		if got := g.count(id); got != n {
			t.Errorf("%s ran %d times, want %d", id, got, n)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
}

func approve(t *testing.T, g *graphRun, task Task) Task {
	t.Helper()
	i := slices.IndexFunc(task.Decisions, func(d Decision) bool { return d.Status == "pending" })
	if i < 0 {
		t.Fatalf("no question: state=%s reason=%s", task.State, task.Reason)
	}
	if _, err := g.ResolveDecision(t.Context(), g.scope, task.ID, "owner", ResolveDecisionRequest{DecisionID: task.Decisions[i].ID, Response: "approve"}); err != nil {
		t.Fatal(err)
	}
	return waitForTaskState(t, g.Service, g.scope, task.ID, over)
}

func TestVideoRunsOnlyWhatAChangedSentenceAffects(t *testing.T) {
	g, dir := videoRun(t, false)
	task := g.wait(t, over)
	if task.State != TaskNeedsInput {
		t.Fatalf("no preview: state=%s reason=%s", task.State, task.Reason)
	}
	g.wantRuns(t, map[string]int{"research": 1, "script": 1, "narration": 1, "visuals": 1, "subtitles": 1, "render": 1})

	write(t, filepath.Join(dir, "script/lines.md"), "one THREE facts")
	g.mustAct(t, "task", TaskActionRequest{Action: "record_artifact", Artifact: &Artifact{Name: "script/lines.md", Path: "script/lines.md", ProducerNode: "script"}})
	task = g.wait(t, func(v Task) bool { return over(v) && g.count("render") == 2 })
	g.wantRuns(t, map[string]int{"research": 1, "script": 1, "narration": 2, "visuals": 1, "subtitles": 2, "render": 2})
	if task = approve(t, g, task); task.State != TaskDone || task.DoneAt == nil {
		t.Fatalf("state=%s reason=%s", task.State, task.Reason)
	}
	want := "picture of a cat, a dog + voice of one THREE facts + text of voice of one THREE facts"
	if got := readFile(t, filepath.Join(dir, "out/video.mp4")); got != want {
		t.Fatalf("the video is %q", got)
	}
	// The first preview is still there.
	old := versionsOf(task, "out/video.mp4")
	if len(old) != 2 || old[1].Version != 2 || strings.Contains(g.open(t, "task", old[0].ID), "THREE") || g.open(t, "task", old[1].ID) != want {
		t.Fatalf("versions %+v", old)
	}
}

func TestFailedRenderKeepsTheAssets(t *testing.T) {
	g, dir := videoRun(t, true)
	task := g.wait(t, over)
	g.wantRuns(t, map[string]int{"research": 1, "script": 1, "narration": 1, "visuals": 1, "subtitles": 1, "render": 2})
	if task = approve(t, g, task); task.State != TaskDone || !strings.HasPrefix(readFile(t, filepath.Join(dir, "out/video.mp4")), "picture of") {
		t.Fatalf("state=%s reason=%s", task.State, task.Reason)
	}
}

// An asset that got lost comes back from its copy, without a new run of its step.
func TestLostInputComesBack(t *testing.T) {
	dir := t.TempDir()
	g := newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.NodeID == "a" {
			write(t, filepath.Join(dir, "a/x.txt"), "asset")
			return ExecutionStatus{State: "completed", Summary: outputs("a/x.txt")}, nil
		}
		if try == 1 {
			_ = os.Remove(filepath.Join(dir, "a/x.txt"))
			return ExecutionStatus{State: "failed", Error: "stopped"}, nil
		}
		if got := readFile(t, filepath.Join(dir, "a/x.txt")); got != "asset" {
			t.Errorf("the input is %q", got)
		}
		write(t, filepath.Join(dir, "b/y.txt"), "ok")
		return ExecutionStatus{State: "completed", Summary: outputs("b/y.txt")}, nil
	})
	g.startIn(t, dir, []PlanNode{scoped(workStep("a"), "a/"), scoped(workStep("b", "a"), "b/")}, input("a", "b", "a/x.txt"))
	if task := g.wait(t, over); task.State != TaskDone || g.count("a") != 1 || g.count("b") != 2 {
		t.Fatalf("state=%s a=%d b=%d reason=%s", task.State, g.count("a"), g.count("b"), task.Reason)
	}
}

func TestPlainFolderWritersWaitForEachOther(t *testing.T) {
	for name, tc := range map[string]struct {
		one, two []string
		most     int32
	}{
		"other files":  {[]string{"a/"}, []string{"b/"}, 2},
		"same files":   {[]string{"src/"}, []string{"src/x.txt"}, 1},
		"letter case":  {[]string{"Src/"}, []string{"src/x.txt"}, 1},
		"pattern":      {[]string{"src/*.txt"}, []string{"src/x.txt"}, 1},
		"not declared": {nil, []string{"b/"}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			var now, most atomic.Int32
			var both sync.WaitGroup
			both.Add(2)
			g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
				most.Store(max(most.Load(), now.Add(1)))
				both.Done()
				if tc.most == 2 {
					both.Wait()
					most.Store(2)
				} else {
					time.Sleep(60 * time.Millisecond)
				}
				now.Add(-1)
				return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done"}`)}, nil
			})
			g.startIn(t, t.TempDir(), []PlanNode{scoped(workStep("one"), tc.one...), scoped(workStep("two"), tc.two...)})
			if task := g.wait(t, over); task.State != TaskDone || most.Load() != tc.most {
				t.Fatalf("state=%s at once=%d reason=%s", task.State, most.Load(), task.Reason)
			}
		})
	}
}

// oneFile runs one step that writes text to notes.md in a plain folder.
func oneFile(t *testing.T, before string) (g *graphRun, dir string, task Task) {
	t.Helper()
	dir = t.TempDir()
	if before != "" {
		write(t, filepath.Join(dir, "notes.md"), before)
	}
	g = newGraphRun(t, func(r ExecutionRequest, try int) (ExecutionStatus, error) {
		if r.NodeID == planNodeID {
			return ExecutionStatus{State: "completed", Summary: "no plan"}, nil
		}
		if r.StructuredReview {
			return ExecutionStatus{State: "completed", Summary: fakeStructuredReview(r, "met", "ok")}, nil
		}
		write(t, filepath.Join(r.WorktreePath, "notes.md"), "result")
		write(t, filepath.Join(r.WorktreePath, "extra.md"), "extra")
		return ExecutionStatus{State: "completed", Summary: outputs("notes.md")}, nil
	})
	g.startIn(t, dir, []PlanNode{workStep("w")})
	task = g.wait(t, over)
	g.wg.Wait()
	return g, dir, task
}

func TestPlainResultUndoAndUse(t *testing.T) {
	g, dir, task := oneFile(t, "mine")
	if task.State != TaskDone || task.ResultPlace != resultInProject || !slices.Equal(task.ChangedFiles, []string{"extra.md", "notes.md"}) || !slices.Contains(task.AllowedActions, "undo_result") {
		t.Fatalf("state=%s place=%s files=%v actions=%v", task.State, task.ResultPlace, task.ChangedFiles, task.AllowedActions)
	}
	if events(t, g, "result.delivered") != 1 {
		t.Fatal("the delivery is not in the history")
	}
	task = g.mustAct(t, "task", TaskActionRequest{Action: "undo_result"})
	if readFile(t, filepath.Join(dir, "notes.md")) != "mine" || readFile(t, filepath.Join(dir, "extra.md")) != "(missing)" || !slices.Contains(task.AllowedActions, "use_result") {
		t.Fatalf("undo left %q, actions %v", readFile(t, filepath.Join(dir, "notes.md")), task.AllowedActions)
	}
	task = g.mustAct(t, "task", TaskActionRequest{Action: "use_result"})
	if task.State != TaskDone || task.ResultPlace != resultInProject || readFile(t, filepath.Join(dir, "notes.md")) != "result" || readFile(t, filepath.Join(dir, "extra.md")) != "extra" {
		t.Fatalf("use: state=%s place=%s reason=%s", task.State, task.ResultPlace, task.Reason)
	}
	// An edit of the owner is never lost.
	write(t, filepath.Join(dir, "notes.md"), "my edit")
	if _, err := g.act(t, "task", TaskActionRequest{Action: "undo_result"}); codeOf(err) != "owner_edits_present" {
		t.Fatalf("undo over an edit: %v", err)
	}
	if readFile(t, filepath.Join(dir, "notes.md")) != "my edit" || readFile(t, filepath.Join(dir, "extra.md")) != "extra" {
		t.Fatal("a refused undo changed the folder")
	}
}

// conflictRun ends with a file that the owner changed after its step finished.
func conflictRun(t *testing.T) (*graphRun, string, Task) {
	t.Helper()
	dir := t.TempDir()
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == "b" {
			write(t, filepath.Join(dir, "a/x.txt"), "owner")
			_ = os.Remove(filepath.Join(dir, "a/gone.txt"))
			write(t, filepath.Join(dir, "b/y.txt"), "y")
			return ExecutionStatus{State: "completed", Summary: outputs("b/y.txt")}, nil
		}
		write(t, filepath.Join(dir, "a/x.txt"), "task")
		write(t, filepath.Join(dir, "a/gone.txt"), "asset")
		return ExecutionStatus{State: "completed", Summary: outputs("a/x.txt", "a/gone.txt")}, nil
	})
	g.startIn(t, dir, []PlanNode{scoped(workStep("a"), "a/"), scoped(workStep("b", "a"), "b/")})
	task := g.wait(t, over)
	if d := task.Decisions; task.State != TaskNeedsInput || len(d) != 1 || d[0].Kind != gitIntegration || d[0].Action != "save_owner_changes" || !strings.Contains(d[0].Reason, "a/x.txt") {
		t.Fatalf("state=%s decisions=%+v", task.State, d)
	}
	if readFile(t, filepath.Join(dir, "a/x.txt")) != "owner" {
		t.Fatal("the owner's file changed before the answer")
	}
	return g, dir, task
}

func TestDestinationConflict(t *testing.T) {
	answer := func(g *graphRun, task Task, response string) Task {
		if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: task.Decisions[0].ID, Response: response}); err != nil {
			t.Fatal(err)
		}
		return g.wait(t, over)
	}
	t.Run("save", func(t *testing.T) {
		g, dir, task := conflictRun(t)
		task = answer(g, task, "save")
		if task.State != TaskDone || task.ResultPlace != resultInProject || readFile(t, filepath.Join(dir, "a/x.txt")) != "task" || readFile(t, filepath.Join(dir, "a/gone.txt")) != "asset" {
			t.Fatalf("state=%s place=%s reason=%s", task.State, task.ResultPlace, task.Reason)
		}
		i := slices.IndexFunc(task.Artifacts, func(a Artifact) bool { return a.Kind == KindOriginal && a.Path == "a/x.txt" })
		if i < 0 || g.open(t, "task", task.Artifacts[i].ID) != "owner" {
			t.Fatalf("the owner's version is lost: %+v", task.Artifacts)
		}
		g.mustAct(t, "task", TaskActionRequest{Action: "undo_result"})
		if readFile(t, filepath.Join(dir, "a/x.txt")) != "owner" {
			t.Fatal("undo did not bring the owner's version back")
		}
	})
	t.Run("keep", func(t *testing.T) {
		g, dir, task := conflictRun(t)
		task = answer(g, task, "keep")
		if task.State != TaskDone || task.ResultPlace != resultOnBranch || readFile(t, filepath.Join(dir, "a/x.txt")) != "owner" {
			t.Fatalf("state=%s place=%s", task.State, task.ResultPlace)
		}
	})
}

func TestPartialDeliveryGoesOn(t *testing.T) {
	dir := t.TempDir()
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == "b" {
			// The files get lost, and one folder cannot be made again.
			_ = os.RemoveAll(filepath.Join(dir, "a"))
			_ = os.RemoveAll(filepath.Join(dir, "z"))
			write(t, filepath.Join(dir, "z"), "in the way")
			write(t, filepath.Join(dir, "b/y.txt"), "y")
			return ExecutionStatus{State: "completed", Summary: outputs("b/y.txt")}, nil
		}
		write(t, filepath.Join(dir, "a/x.txt"), "x")
		write(t, filepath.Join(dir, "z/x.txt"), "z")
		return ExecutionStatus{State: "completed", Summary: outputs("a/x.txt", "z/x.txt")}, nil
	})
	g.startIn(t, dir, []PlanNode{scoped(workStep("a"), "a/", "z/"), scoped(workStep("b", "a"), "b/")})
	task := g.wait(t, over)
	if task.State != TaskNeedsInput || task.DoneAt != nil || events(t, g, "result.delivered") != 0 {
		t.Fatalf("a partial delivery is not Done: %s %s", task.State, task.Reason)
	}
	if err := os.Remove(filepath.Join(dir, "z")); err != nil {
		t.Fatal(err)
	}
	if _, err := g.ResolveDecision(t.Context(), g.scope, "task", "owner", ResolveDecisionRequest{DecisionID: task.Decisions[0].ID, Response: "retry"}); err != nil {
		t.Fatal(err)
	}
	task = g.wait(t, over)
	if task.State != TaskDone || readFile(t, filepath.Join(dir, "z/x.txt")) != "z" || readFile(t, filepath.Join(dir, "a/x.txt")) != "x" || g.count("a") != 1 {
		t.Fatalf("state=%s reason=%s a=%d", task.State, task.Reason, g.count("a"))
	}
}

func TestRestoreMakesANewVersion(t *testing.T) {
	g, dir, task := oneFile(t, "mine")
	i := slices.IndexFunc(task.Artifacts, func(a Artifact) bool { return a.Kind == KindOriginal })
	if i < 0 || !slices.Contains(task.AllowedActions, "restore_artifact") {
		t.Fatalf("no earlier version: %+v", task.Artifacts)
	}
	restore := TaskActionRequest{Action: "restore_artifact", Artifact: &Artifact{ID: task.Artifacts[i].ID}}
	if _, err := g.PerformTaskAction(t.Context(), g.scope, "task", "agent:lana", restore); !errors.Is(err, ErrForbidden) {
		t.Fatalf("an agent restored: %v", err)
	}
	got := g.mustAct(t, "task", restore)
	v := versionsOf(got, "notes.md")
	if got.State != TaskDone || len(v) != 2 || v[1].Version != 2 || v[0].SupersededBy != v[1].ID || readFile(t, filepath.Join(dir, "notes.md")) != "mine" {
		t.Fatalf("state=%s versions=%+v", got.State, v)
	}
	if g.open(t, "task", v[0].ID) != "result" {
		t.Fatal("the replaced version is lost")
	}
	write(t, filepath.Join(dir, "notes.md"), "my edit")
	if _, err := g.act(t, "task", TaskActionRequest{Action: "restore_artifact", Artifact: &Artifact{ID: v[0].ID}}); codeOf(err) != "file_changed" || readFile(t, filepath.Join(dir, "notes.md")) != "my edit" {
		t.Fatalf("restore over an edit: %v", err)
	}
}

func TestOpenArtifactShowsExactlyThatVersion(t *testing.T) {
	g, dir, task := oneFile(t, "")
	v := versionsOf(task, "notes.md")[0]
	write(t, filepath.Join(dir, "notes.md"), "newer")
	if got := g.open(t, "task", v.ID); got != "result" {
		t.Fatalf("got %q", got)
	}
	if _, err := g.OpenArtifact(t.Context(), Scope{Kind: ScopeProject, ProjectID: "other"}, "task", v.ID); err == nil {
		t.Fatal("another project opened it")
	}
	copyAt := g.evidence.copyPath("task", v.Digest)
	if st, err := os.Stat(copyAt); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("the copy is not private: %v %v", st, err)
	}
	if err := os.Remove(copyAt); err != nil {
		t.Fatal(err)
	}
	if _, err := g.OpenArtifact(t.Context(), g.scope, "task", v.ID); codeOf(err) != "no_copy" {
		t.Fatalf("a newer file must not stand in for this version: %v", err)
	}
}

func TestOpenArtifactFromGitAndFolder(t *testing.T) {
	work := func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		write(t, filepath.Join(r.WorktreePath, "site/a.txt"), "a")
		write(t, filepath.Join(r.WorktreePath, "site/b/c.txt"), "c")
		return ExecutionStatus{State: "completed", Summary: outputs("site", "site/a.txt")}, nil
	}
	for name, dir := range map[string]string{"git": initTempGitRepo(t), "plain": t.TempDir()} {
		t.Run(name, func(t *testing.T) {
			g := newGraphRun(t, work)
			g.startIn(t, dir, []PlanNode{workStep("w")})
			task := g.wait(t, over)
			if task.State != TaskDone {
				t.Fatalf("state=%s reason=%s", task.State, task.Reason)
			}
			write(t, filepath.Join(dir, "site/a.txt"), "newer")
			if got := g.open(t, "task", versionsOf(task, "site/a.txt")[0].ID); got != "a" {
				t.Fatalf("file %q", got)
			}
			raw := g.open(t, "task", versionsOf(task, "site")[0].ID)
			z, err := zip.NewReader(bytes.NewReader([]byte(raw)), int64(len(raw)))
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, f := range z.File {
				if !strings.HasSuffix(f.Name, "/") {
					names = append(names, f.Name)
				}
			}
			slices.Sort(names)
			if !slices.Equal(names, []string{"site/a.txt", "site/b/c.txt"}) {
				t.Fatalf("zip %v", names)
			}
		})
	}
}

func TestNewContractRechecksOnlyWhoUsesIt(t *testing.T) {
	g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		write(t, filepath.Join(r.WorktreePath, r.NodeID+".txt"), r.NodeID)
		return ExecutionStatus{State: "completed", Summary: report(`{"outcome":"done"}`)}, nil
	})
	api, ui, docs := workStep("api"), workStep("ui"), workStep("docs")
	api.Contracts, ui.Contracts = []string{"API"}, []string{"API"}
	gate := workStep("last", "api", "ui", "docs")
	gate.Checks = []StageGate{{ID: "ok", Name: "Look", Kind: "human_approval", Required: true}}
	g.start(t, []PlanNode{api, ui, docs, gate})
	g.wait(t, over)
	contract := func(text string) {
		g.mustAct(t, "task", TaskActionRequest{Action: "record_artifact", Artifact: &Artifact{Name: "API", Kind: KindContract, Summary: text}})
	}
	contract("GET /users")
	g.wait(t, func(v Task) bool { return over(v) && g.count("api") == 2 && g.count("ui") == 2 })
	contract("GET /users") // The same text is no new version.
	task := g.wait(t, over)
	g.wantRuns(t, map[string]int{"api": 2, "ui": 2, "docs": 1, "last": 1})
	if v := versionsOf(task, "API"); len(v) != 1 {
		t.Fatalf("contract versions %+v", v)
	}
}

// A result that needs a check or an approval reaches no other step before that.
func TestChecksRunBeforeTheResultIsUsed(t *testing.T) {
	for name, check := range map[string]StageGate{
		"failed check": {ID: "c", Name: "size", Kind: "automated_check", Required: true, Command: "grep -q good a.md"},
		"approval":     {ID: "c", Name: "Look at it", Kind: "human_approval", Required: true},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
				write(t, filepath.Join(r.WorktreePath, r.NodeID+".md"), "text")
				return ExecutionStatus{State: "completed", Summary: outputs(r.NodeID + ".md")}, nil
			})
			a := scoped(workStep("a"), "a.md")
			a.Checks = []StageGate{check}
			g.startIn(t, t.TempDir(), []PlanNode{a, scoped(workStep("b", "a"), "b.md")}, input("a", "b", "a.md"))
			task := g.wait(t, over)
			if task.State != TaskNeedsInput || g.count("b") != 0 {
				t.Fatalf("state=%s, b ran %d times", task.State, g.count("b"))
			}
			if check.Kind == "human_approval" {
				if task = approve(t, g, task); task.State != TaskDone || g.count("b") != 1 {
					t.Fatalf("state=%s reason=%s, b ran %d times", task.State, task.Reason, g.count("b"))
				}
			}
		})
	}
}

// The owner's own file always survives an undo, also where the first look at
// the folder is hard. When Lana has no copy, the undo stops and names the file.
func TestUndoNeverDeletesAnOwnerFile(t *testing.T) {
	many := func(n int) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
				t.Fatal(err)
			}
			for i := range n {
				if err := os.WriteFile(filepath.Join(dir, "assets", strconv.Itoa(i)), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	for name, tc := range map[string]struct {
		file   string
		output string // what the step reports, when that is not the file
		claim  []string
		prep   func(*testing.T, string)
		refuse bool
	}{
		"hidden":                {file: ".github/ci.yml"},
		"outside the claim":     {file: "README.md", claim: []string{"docs/"}},
		"in an output folder":   {file: "out/mine.md", output: "out"},
		"more than 5000 files":  {file: "notes.md", prep: many(5001)},
		"too many files to see": {file: "notes.md", prep: many(maxSeenFiles + 1), refuse: true},
		"in a skipped folder":   {file: "node_modules/a.js", refuse: true},
		"with a password":       {file: "server.key", refuse: true},
		"too large to copy": {file: "big.bin", claim: []string{"docs/"}, refuse: true, prep: func(t *testing.T, dir string) {
			if err := os.Truncate(filepath.Join(dir, "big.bin"), maxOtherFile+1); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			at := filepath.Join(dir, filepath.FromSlash(tc.file))
			write(t, at, "mine")
			if tc.prep != nil {
				tc.prep(t, dir)
			}
			g := newGraphRun(t, func(ExecutionRequest, int) (ExecutionStatus, error) {
				write(t, at, "agent")
				write(t, filepath.Join(dir, "new.md"), "new")
				return ExecutionStatus{State: "completed", Summary: outputs(cmp.Or(tc.output, tc.file), "new.md")}, nil
			})
			g.startIn(t, dir, []PlanNode{scoped(workStep("a"), tc.claim...)})
			if task := g.wait(t, over); task.State != TaskDone {
				t.Fatalf("state=%s reason=%s", task.State, task.Reason)
			}
			_, err := g.act(t, "task", TaskActionRequest{Action: "undo_result"})
			got, added := readFile(t, at), readFile(t, filepath.Join(dir, "new.md"))
			if tc.refuse {
				if err == nil || !strings.Contains(err.Error(), tc.file) || got != "agent" || added != "new" {
					t.Fatalf("err=%v file=%q new=%q", err, got, added)
				}
				return
			}
			if err != nil || got != "mine" || added != "(missing)" {
				t.Fatalf("err=%v file=%q new=%q", err, got, added)
			}
		})
	}
}

// A file that differs only in letter case may be the owner's file on this disk.
func TestUndoSeesOtherLetterCase(t *testing.T) {
	f := folderFiles{Owner: map[string]string{"README.md": "sha256:x"}}
	for name, want := range map[string]bool{"readme.md": false, "new.md": true, ".git/config": false} {
		if got := f.isNew(name); got != want {
			t.Errorf("%s is new: %v", name, got)
		}
	}
	if (folderFiles{Partial: true}).isNew("new.md") || (folderFiles{Unsure: map[string]bool{"new.md": true}}).isNew("new.md") {
		t.Error("an unknown file counts as new")
	}
}

// A file that the owner made and only registered with the task stays theirs.
func TestUndoKeepsARecordedOwnerFile(t *testing.T) {
	var g *graphRun
	dir := t.TempDir()
	g = newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
		if r.NodeID == "b" {
			write(t, filepath.Join(dir, "mine.md"), "mine")
			g.mustAct(t, "task", TaskActionRequest{Action: "record_artifact", Artifact: &Artifact{Name: "mine.md", Path: "mine.md"}})
		}
		write(t, filepath.Join(dir, r.NodeID+".md"), "x")
		return ExecutionStatus{State: "completed", Summary: outputs(r.NodeID + ".md")}, nil
	})
	g.startIn(t, dir, []PlanNode{scoped(workStep("a"), "a.md"), scoped(workStep("b", "a"), "b.md")})
	if task := g.wait(t, over); task.State != TaskDone {
		t.Fatalf("state=%s reason=%s", task.State, task.Reason)
	}
	g.mustAct(t, "task", TaskActionRequest{Action: "undo_result"})
	if readFile(t, filepath.Join(dir, "mine.md")) != "mine" || readFile(t, filepath.Join(dir, "a.md")) != "(missing)" {
		t.Fatalf("mine.md is %q", readFile(t, filepath.Join(dir, "mine.md")))
	}
}

// A later step puts the owner's text back. The delivery must not bring the
// text of the earlier step again.
func TestDeliveryTakesTheNewestContent(t *testing.T) {
	for name, named := range map[string]string{"named": "conf.txt", "not named": "other.txt"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, filepath.Join(dir, "conf.txt"), "mine")
			g := newGraphRun(t, func(r ExecutionRequest, _ int) (ExecutionStatus, error) {
				if r.NodeID == "a" {
					write(t, filepath.Join(dir, "conf.txt"), "wrong")
					return ExecutionStatus{State: "completed", Summary: outputs("conf.txt")}, nil
				}
				write(t, filepath.Join(dir, "conf.txt"), "mine")
				write(t, filepath.Join(dir, "other.txt"), "x")
				return ExecutionStatus{State: "completed", Summary: outputs(named)}, nil
			})
			g.startIn(t, dir, []PlanNode{workStep("a"), workStep("b", "a")})
			task := g.wait(t, over)
			if got := readFile(t, filepath.Join(dir, "conf.txt")); task.State != TaskDone || got != "mine" {
				t.Fatalf("state=%s reason=%s: the folder has %q", task.State, task.Reason, got)
			}
			g.mustAct(t, "task", TaskActionRequest{Action: "undo_result"})
			if got := readFile(t, filepath.Join(dir, "conf.txt")); got != "mine" {
				t.Fatalf("after undo the folder has %q", got)
			}
		})
	}
}

func TestOpenArtifactMediaType(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"voice.mp3":  {"\xff\xfb\x90\x00", "audio/mpeg"},
		"voice.m4a":  {"\x00\x00\x00\x1cftypM4A ", "audio/mp4"},
		"voice.wav":  {"RIFF\x00\x00\x00\x00WAVE", "audio/wav"},
		"clip.mov":   {"\x00\x00\x00\x14ftypqt  ", "video/quicktime"},
		"notes.md":   {"<!-- note --><h1>x</h1>", "text/plain; charset=utf-8"},
		"data.csv":   {"a,b", "text/plain; charset=utf-8"},
		"data.json":  {"{}", "text/plain; charset=utf-8"},
		"page.html":  {"<html>", "text/html; charset=utf-8"},
		"shape.svg":  {"<svg>", "image/svg+xml"},
		"fake.png":   {"<html>", "text/html; charset=utf-8"},
		"binary.bin": {"\x00\x01", "application/octet-stream"},
	} {
		if got := mediaType(name, []byte(tc.text)); got != tc.want {
			t.Errorf("%s is %s, want %s", name, got, tc.want)
		}
	}
}
