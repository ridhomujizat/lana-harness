package orchestration

import (
	"context"
	"errors"
	"fmt"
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
		{"claude-code", "claude", "-p --output-format stream-json --verbose --dangerously-skip-permissions --model chosen", "-p --output-format stream-json --verbose --permission-mode plan --model chosen"},
		{"codex", "codex", "exec --sandbox workspace-write --skip-git-repo-check --model chosen", "exec --sandbox read-only --skip-git-repo-check --model chosen"},
		{"antigravity", "agy", "--dangerously-skip-permissions --model chosen --output-format stream-json -p", "--mode plan --model chosen --output-format stream-json -p"},
		{"command-code", "cmd", "--yolo --trust --model chosen --output-format json --max-turns 1000000 -p", "--permission-mode dont-ask --model chosen --output-format json --max-turns 1000000 -p"},
		{"omp", "omp", "-p --approval-mode write --model chosen", "-p --approval-mode always-ask --no-tools --tools read,grep --model chosen"},
		{"dsh", "dsh", "--profile headless", "--profile headless"},
	} {
		for role, flags := range map[string]string{RoleWorker: tc.work, RoleReviewer: tc.review} {
			t.Run(tc.id+"/"+role, func(t *testing.T) {
				if role == RoleWorker && runtime.GOOS != "darwin" {
					switch tc.id {
					case "command-code":
						t.Skip("this worker needs the macOS sandbox")
					case "claude-code":
						flags = "-p --output-format stream-json --verbose --permission-mode acceptEdits --model chosen"
					case "antigravity":
						flags = "--mode auto --sandbox --model chosen --output-format stream-json -p"
					}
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
				prompt := formatScopedPrompt(req)
				if tc.id == "antigravity" && role == RoleReviewer {
					prompt += insideReview
				}
				if tc.id == "antigravity" && role == RoleWorker && runtime.GOOS != "darwin" {
					prompt += insideOnly
				}
				want := append(strings.Fields(flags), prompt)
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

func TestHeadlessEffortArguments(t *testing.T) {
	for id, want := range map[string]string{
		"claude-code":  "--model chosen --effort high",
		"codex":        `--model chosen -c model_reasoning_effort="high"`,
		"antigravity":  "--model chosen-high",
		"command-code": "--model chosen --effort high",
		"omp":          "--model chosen --thinking high",
	} {
		ad := NewCLIAdapter(id, id, "fake", AdapterCapabilities{}, nil)
		args, err := ad.headlessArgs(ExecutionRequest{Role: RoleReviewer, ModelID: "chosen", Effort: "high"})
		if got := strings.Join(args, " "); err != nil || !strings.Contains(got, want+" ") {
			t.Errorf("%s: args = %q, %v; want %q", id, got, err, want)
		}
	}
	ad := NewCLIAdapter("dsh", "dsh", "fake", AdapterCapabilities{}, nil)
	if _, err := ad.headlessArgs(ExecutionRequest{Role: RoleReviewer, Effort: "high"}); err == nil {
		t.Error("dsh took an effort it cannot use")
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

// These tools work without their own permission checks, so macOS must keep
// their writes inside the step's folders.
func TestUnaskedWorkersWriteOnlyToTheirFolders(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the sandbox is part of macOS")
	}
	for _, tc := range []struct {
		id, bin string
		account bool
		allowed []string
		refused []string
	}{
		{"command-code", "cmd", false, []string{"home/.commandcode/s.txt"}, []string{"home/.claude/s.txt"}},
		{"claude-code", "claude", false, []string{"home/.claude/s.txt", "home/.claude.json", "home/.claude.json.tmp.1"}, []string{"home/.claude/settings.json", "home/.claude/hooks/h.sh"}},
		{"claude-code", "claude", true, []string{"account/s.txt", "home/.claude/s.txt"}, []string{"account/settings.json", "home/.claude/settings.json", "home/.claude.json"}},
		{"antigravity", "agy", false, []string{"home/.gemini/s.txt"}, []string{"home/.gemini/GEMINI.md", "home/.gemini/config/c.json"}},
		{"antigravity", "agy", true, []string{"account/.gemini/s.txt"}, []string{"home/.gemini/s.txt", "account/.gemini/config/c.json"}},
	} {
		t.Run(fmt.Sprintf("%s/account=%v", tc.id, tc.account), func(t *testing.T) {
			base := t.TempDir()
			for _, d := range []string{"bin", "work (1)/.git", "evidence", "outside", "tmp", "home/.claude/hooks", "home/.gemini/config", "account/.gemini/config"} {
				if err := os.MkdirAll(filepath.Join(base, d), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			work := filepath.Join(base, "work (1)")
			t.Setenv("PATH", filepath.Join(base, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("HOME", filepath.Join(base, "home"))
			t.Setenv("TMPDIR", filepath.Join(base, "tmp"))
			allowed := append([]string{"work (1)/own.txt", "evidence/shot.txt", "tmp/t.txt"}, tc.allowed...)
			refused := append([]string{"outside/x.txt", "home/.zshrc", "work (1)/.git/config"}, tc.refused...)
			script := ""
			for _, f := range append(slices.Clone(allowed), refused...) {
				script += fmt.Sprintf("echo x 2>/dev/null >'%s'\n", filepath.Join(base, f))
			}
			fakePrintClient(t, filepath.Join(base, "bin"), tc.bin, script+"echo done")
			reg := NewAdapterRegistry()
			RegisterDefaultAdapters(reg, nil)
			ad, _ := reg.Get(tc.id)
			req := ExecutionRequest{Role: RoleWorker, AttemptID: "sandbox", Goal: "x", Workspace: work, WorktreePath: work, EvidenceDir: filepath.Join(base, "evidence")}
			if tc.account {
				req.AccountRef = filepath.Join(base, "account")
			}
			handle, err := ad.Start(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			if status, err := ad.Wait(t.Context(), handle); err != nil || status.State != "completed" {
				t.Fatalf("status = %+v, %v", status, err)
			}
			for _, f := range allowed {
				if _, err := os.Stat(filepath.Join(base, f)); err != nil {
					t.Errorf("%s was refused", f)
				}
			}
			for _, f := range refused {
				if _, err := os.Stat(filepath.Join(base, f)); err == nil {
					t.Errorf("%s was written", f)
				}
			}
		})
	}
}

func TestCodexWorkerMayWriteProof(t *testing.T) {
	a := NewCLIAdapter("codex", "Codex", "codex", fullCaps(false), nil)
	for role, want := range map[string]bool{RoleWorker: true, RoleReviewer: false} {
		args, err := a.headlessArgs(ExecutionRequest{Role: role, EvidenceDir: "/proof"})
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.Index(args, "--add-dir"); (i >= 0 && args[i+1] == "/proof") != want {
			t.Fatalf("%s args = %v", role, args)
		}
	}
}

func TestAntigravityWithoutTheMacSandbox(t *testing.T) {
	was := hasSandbox
	hasSandbox = func() bool { return false }
	t.Cleanup(func() { hasSandbox = was })
	reg := NewAdapterRegistry()
	RegisterDefaultAdapters(reg, nil)
	ad, _ := reg.Get("antigravity")
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	fakePrintClient(t, dir, "agy", `printf '%s ' "$@" >args
echo "agy: no output produced: a tool was denied" >&2`)
	handle, err := ad.Start(t.Context(), ExecutionRequest{Role: RoleWorker, AttemptID: "a", Goal: "work", Workspace: dir, WorktreePath: dir, EvidenceDir: "/proof"})
	if err != nil {
		t.Fatal(err)
	}
	status, err := ad.Wait(t.Context(), handle)
	if err != nil || status.State != "failed" || !strings.Contains(status.Error, "a tool was denied") {
		t.Fatalf("result = %+v, %v", status, err)
	}
	if args, _ := os.ReadFile(filepath.Join(dir, "args")); !strings.HasPrefix(string(args), "--mode auto --sandbox --add-dir /proof ") || !strings.Contains(string(args), "only inside the current folder") {
		t.Fatalf("args = %s", args)
	}
}

func TestGoCachesStayOutOfTheProject(t *testing.T) {
	was := hasSandbox
	t.Cleanup(func() { hasSandbox = was })
	hasSandbox = func() bool { return true }
	dir, tmp := t.TempDir(), t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("TMPDIR", tmp)
	build := "GOCACHE=" + filepath.Join(tmp, "lana-go", "build")
	if got := goCaches(t.Context(), false); !slices.Equal(got, []string{build}) {
		t.Fatalf("without Go: %v", got)
	}
	fakePrintClient(t, dir, "go", `printf '/my mods\nhttps://proxy.example,direct\n'`)
	if got := goCaches(t.Context(), true); !slices.Equal(got, []string{build}) {
		t.Fatalf("offline: %v", got)
	}
	want := []string{build, "GOMODCACHE=" + filepath.Join(tmp, "lana-go", "mod"), "GOPROXY=file:///my%20mods/cache/download,https://proxy.example,direct"}
	if got := goCaches(t.Context(), false); !slices.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
	hasSandbox = func() bool { return false }
	if got := goCaches(t.Context(), false); got != nil {
		t.Fatalf("no sandbox: %v", got)
	}
}

// Lana gives out the steps, so Claude Code starts no helpers in a Project.
func TestClaudeWorkerStartsNoOtherAgents(t *testing.T) {
	a := NewCLIAdapter("claude-code", "Claude Code", "claude", fullCaps(false), nil)
	for kind, want := range map[ScopeKind]bool{ScopeProject: true, ScopeWorkbench: false} {
		args, err := a.headlessArgs(ExecutionRequest{Role: RoleWorker, Scope: Scope{Kind: kind}, ConversationID: "c", Goal: "g"})
		if err != nil || slices.Contains(args, "--disallowedTools=Agent,Task") != want {
			t.Errorf("%s: %v %v", kind, args, err)
		}
	}
}

// A key in the environment of Lana makes a signed-in tool pay for each call. A
// step of a Project gets it only when the owner chose a paid account.
func TestProjectStepGetsNoAPIKeyOfItsTool(t *testing.T) {
	bin := t.TempDir()
	fakePrintClient(t, bin, "claude", `printf '{"type":"result","subtype":"success","result":"key=%s%s"}\n' "$ANTHROPIC_API_KEY" "$CLAUDE_CODE_USE_BEDROCK"`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ANTHROPIC_API_KEY", "synthetic")
	t.Setenv("CLAUDE_CODE_USE_BEDROCK", "1")
	a := NewCLIAdapter("claude-code", "Claude Code", "claude", fullCaps(false), nil)
	for _, c := range []struct {
		scope ScopeKind
		paid  bool
		want  string
	}{{ScopeProject, false, "key="}, {ScopeProject, true, "key=synthetic1"}, {ScopeWorkbench, false, "key=synthetic1"}} {
		st, err := a.runHeadlessCLI(t.Context(), ExecutionRequest{Scope: Scope{Kind: c.scope}, Role: RoleReviewer, Paid: c.paid, Title: "t", Goal: "g", WorktreePath: t.TempDir()})
		if err != nil || strings.TrimSpace(st.Summary) != c.want {
			t.Errorf("%s, paid %v: %q, %v", c.scope, c.paid, st.Summary, err)
		}
	}
	if got := (&BuiltinCLIAdapter{id: "codex"}).planEnv([]string{"CODEX_API_KEY=x", "HOME=/h"}); len(got) != 1 {
		t.Errorf("codex gets %v", got)
	}
}

func TestWorkerNpmCacheOutsideRepository(t *testing.T) {
	bin, tmp := t.TempDir(), t.TempDir()
	fakePrintClient(t, bin, "claude", `printf '{"type":"result","subtype":"success","result":"%s"}\n' "$npm_config_cache"`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TMPDIR", tmp)
	t.Setenv("npm_config_cache", ".npm-cache")
	a := NewCLIAdapter("claude-code", "Claude Code", "claude", fullCaps(false), nil)
	st, err := a.runHeadlessCLI(t.Context(), ExecutionRequest{Scope: Scope{Kind: ScopeProject}, Role: RoleWorker, Title: "test", Goal: "test", WorktreePath: t.TempDir()})
	if err != nil || strings.TrimSpace(st.Summary) != filepath.Join(tmp, "lana-npm") {
		t.Fatalf("cache=%q err=%v", st.Summary, err)
	}
}
