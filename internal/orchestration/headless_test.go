package orchestration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func fakePrintClient(t *testing.T, dir, bin, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, bin), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestHeadlessRoleArguments(t *testing.T) {
	ctx := context.Background()
	reg := NewAdapterRegistry()
	RegisterDefaultAdapters(reg, nil)
	for _, tc := range []struct {
		id, bin, work, review string
	}{
		{"claude-code", "claude", "-p --output-format text --permission-mode acceptEdits --model chosen", "-p --output-format text --permission-mode plan --model chosen"},
		{"codex", "codex", "exec --sandbox workspace-write --model chosen", "exec --sandbox read-only --model chosen"},
		{"antigravity", "agy", "--mode accept-edits --model chosen -p", "--mode plan --model chosen -p"},
		{"command-code", "cmd", "--yolo --trust --model chosen -p", "--permission-mode plan --model chosen -p"},
		{"omp", "omp", "-p --approval-mode write --model chosen", "-p --approval-mode always-ask --no-tools --tools read,grep --model chosen"},
		{"dsh", "dsh", "--profile headless", "--profile headless"},
	} {
		for role, flags := range map[string]string{RoleWorker: tc.work, RoleReviewer: tc.review} {
			t.Run(tc.id+"/"+role, func(t *testing.T) {
				if tc.id == "command-code" && role == RoleWorker && runtime.GOOS != "darwin" {
					t.Skip("this worker needs the macOS sandbox")
				}
				dir := t.TempDir()
				t.Setenv("PATH", dir)
				fakePrintClient(t, dir, tc.bin, `printf '%s\0' "$@" >args
printf '%s\n' "$CLAUDE_CONFIG_DIR" "$CODEX_HOME" "$HOME" "$SSH_CONNECTION" >environment
echo done`)
				t.Setenv("SSH_CONNECTION", "10.1.0.2 22 10.1.0.3 22")
				req := ExecutionRequest{Role: role, AttemptID: tc.id + role, Goal: "keep this together", Workspace: t.TempDir(), WorktreePath: dir, ModelID: "chosen"}
				if tc.id == "dsh" {
					req.ModelID = ""
				}
				index, account := map[string]int{"claude-code": 0, "codex": 1, "antigravity": 2}[tc.id]
				if account {
					req.AccountRef = t.TempDir()
				}
				ad, _ := reg.Get(tc.id)
				handle, err := ad.Start(ctx, req)
				if err != nil {
					t.Fatal(err)
				}
				status, err := ad.Wait(ctx, handle)
				if err != nil || status.State != "completed" {
					t.Fatalf("result = %+v, %v", status, err)
				}
				data, err := os.ReadFile(filepath.Join(dir, "args"))
				if err != nil {
					t.Fatal(err)
				}
				got := strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
				want := append(strings.Fields(flags), formatScopedPrompt(req))
				if !slices.Equal(got, want) {
					t.Fatalf("args = %q, want %q", got, want)
				}
				if account {
					data, err := os.ReadFile(filepath.Join(dir, "environment"))
					if err != nil {
						t.Fatal(err)
					}
					env := strings.Split(string(data), "\n")
					if env[index] != req.AccountRef {
						t.Errorf("wrong account for %s", tc.id)
					}
					if tc.id == "antigravity" && env[3] != os.Getenv("SSH_CONNECTION") {
						t.Error("lost SSH connection")
					}
				}
			})
		}
	}
}

func TestHeadlessRefusesPinsBeforeStart(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	fakePrintClient(t, dir, "fake", "echo started >ran")
	for _, id := range []string{"dsh", "command-code", "omp", "antigravity", "claude-code", "codex"} {
		ad := NewCLIAdapter(id, id, "fake", AdapterCapabilities{}, nil)
		req := ExecutionRequest{AccountRef: "unresolved", WorktreePath: dir}
		if _, err := ad.Start(context.Background(), req); err == nil || !strings.Contains(err.Error(), "account") {
			t.Errorf("%s account error = %v", id, err)
		}
		if id == "dsh" {
			req.AccountRef = ""
			req.ModelID = "chosen"
			if _, err := ad.Start(context.Background(), req); err == nil || !strings.Contains(err.Error(), "model") {
				t.Errorf("model error = %v", err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); !os.IsNotExist(err) {
		t.Fatal("started despite unsupported pin")
	}
}

func TestOMPChoicesAndPane(t *testing.T) {
	ctx := context.Background()
	s := NewService(ServiceOptions{})
	defer s.Close()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for _, role := range []string{RoleWorker, RoleReviewer, RoleCoordinator} {
		choices, err := s.ListChoices(ctx, Scope{Kind: ScopeWorkbench, SpaceID: "s"}, role, "")
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(choices, func(c ChoiceCatalogItem) bool { return c.ID == "omp" })
		if role == RoleCoordinator {
			if i >= 0 {
				t.Error("OMP offered as coordinator")
			}
			continue
		}
		if i < 0 || choices[i].Name != "OMP" || choices[i].Available || !strings.Contains(choices[i].Reason, "Install OMP") {
			t.Fatalf("missing OMP choice or install guidance for %s", role)
		}
	}
	fakePrintClient(t, dir, "omp", "echo ok")
	ad, _ := s.Adapters().Get("omp")
	if ok, reason := ad.Available(ctx); !ok {
		t.Fatal(reason)
	}
	if paneAgentToExecutor("OMP", "") != "omp" || paneAgentToExecutor("", "omp") != "omp" {
		t.Fatal("OMP pane not recognized")
	}
}

func TestHeadlessSignInGuidance(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	ctx := context.Background()
	reg := NewAdapterRegistry()
	RegisterDefaultAdapters(reg, nil)
	for _, adapter := range reg.List() {
		a := adapter.(*BuiltinCLIAdapter)
		if a.id == "lana" {
			continue
		}
		for _, stream := range []string{"1", "2"} {
			fakePrintClient(t, dir, a.binary, "echo 'Not logged in. SECRET' >&"+stream+"\nexit 1")
			status, err := a.runHeadlessCLI(ctx, ExecutionRequest{Workspace: dir})
			if err != nil || status.State != "failed" || !strings.Contains(status.Error, a.name) || !strings.Contains(status.Error, "retry") || strings.Contains(status.Error, "SECRET") {
				t.Errorf("%s result %+v, %v", a.id, status, err)
			}
		}
	}
}

func TestHeadlessSignInPrompt(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	fakePrintClient(t, dir, "claude", "echo 'Not logged in · Please run /login'")
	a := NewCLIAdapter("claude-code", "Claude Code", "claude", AdapterCapabilities{}, nil)
	st, err := a.runHeadlessCLI(context.Background(), ExecutionRequest{Workspace: dir})
	if err != nil || st.State != "failed" || !strings.Contains(st.Error, "claude auth login") {
		t.Fatalf("result = %+v, %v", st, err)
	}
}

func TestExitDiagnosticKeepsTaskErrors(t *testing.T) {
	a := NewCLIAdapter("codex", "Codex", "codex", AdapterCapabilities{}, nil)
	work := strings.Repeat("Changed the login form and its credentials check.\n", 30)
	got := a.exitDiagnostic(errors.New("exit status 1"), work, "disk is full")
	if !strings.Contains(got, "disk is full") || strings.Contains(got, "needs authentication") {
		t.Fatalf("task error was hidden: %s", got)
	}
	if got := a.exitDiagnostic(errors.New("exit status 1"), work+"Not logged in. Run login.", ""); !strings.Contains(got, "needs authentication") {
		t.Fatalf("sign-in error was missed: %s", got)
	}
}

func TestHeadlessCloseStopsToolAndItsChildren(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	fakePrintClient(t, dir, "codex", `sleep 60 &
echo $$ $! >pids.tmp
mv pids.tmp pids
wait`)
	reg := NewAdapterRegistry()
	RegisterDefaultAdapters(reg, nil)
	ad, _ := reg.Get("codex")
	handle, err := ad.Start(t.Context(), ExecutionRequest{Role: RoleWorker, AttemptID: "close", Goal: "x", Workspace: dir, WorktreePath: dir})
	if err != nil {
		t.Fatal(err)
	}
	var pids []string
	for deadline := time.Now().Add(5 * time.Second); len(pids) != 2; time.Sleep(10 * time.Millisecond) {
		data, _ := os.ReadFile(filepath.Join(dir, "pids"))
		pids = strings.Fields(string(data))
		if time.Now().After(deadline) {
			t.Fatal("the tool never started")
		}
	}
	ad.(*BuiltinCLIAdapter).Close()
	status, err := ad.Wait(t.Context(), handle)
	if err != nil || status.State == "running" || status.State == "completed" {
		t.Fatalf("after Close = %+v, %v", status, err)
	}
	for _, p := range pids {
		pid, err := strconv.Atoi(p)
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for syscall.Kill(pid, 0) == nil {
			if time.Now().After(deadline) {
				t.Fatalf("process %d still runs", pid)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// Command Code works without its own permission checks, so macOS must keep its
// writes inside the step's folders.
func TestCommandCodeWorkerWritesOnlyToItsFolders(t *testing.T) {
	base := t.TempDir()
	dir := func(name string) string {
		d := filepath.Join(base, name)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		return d
	}
	bin, work, evidence, outside := dir("bin"), dir("work (1)"), dir("evidence"), dir("outside")
	home, tmp := dir("home"), dir("tmp")
	dir("work (1)/.git")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", tmp)
	t.Setenv("OUTSIDE", outside)
	fakePrintClient(t, bin, "cmd", `for f in ./own.txt "$LANA_EVIDENCE_DIR/shot.txt" "$TMPDIR/t.txt" "$HOME/.commandcode/s.txt" \
  "$OUTSIDE/x.txt" "$HOME/.zshrc" ./.git/config; do
  echo x 2>/dev/null >"$f"
done
echo done`)
	reg := NewAdapterRegistry()
	RegisterDefaultAdapters(reg, nil)
	ad, _ := reg.Get("command-code")
	handle, err := ad.Start(t.Context(), ExecutionRequest{Role: RoleWorker, AttemptID: "sandbox", Goal: "x", Workspace: work, WorktreePath: work, EvidenceDir: evidence})
	if err != nil {
		t.Fatal(err)
	}
	status, err := ad.Wait(t.Context(), handle)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "darwin" {
		if status.State != "failed" || !strings.Contains(status.Error, "only work on a Mac") {
			t.Fatalf("without a sandbox = %+v", status)
		}
		return
	}
	if status.State != "completed" {
		t.Fatalf("status = %+v", status)
	}
	for path, want := range map[string]bool{
		filepath.Join(work, "own.txt"):               true,
		filepath.Join(evidence, "shot.txt"):          true,
		filepath.Join(tmp, "t.txt"):                  true,
		filepath.Join(home, ".commandcode", "s.txt"): true,
		filepath.Join(outside, "x.txt"):              false,
		filepath.Join(home, ".zshrc"):                false,
		filepath.Join(work, ".git", "config"):        false,
	} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s written = %v, want %v", path, err == nil, want)
		}
	}
}
