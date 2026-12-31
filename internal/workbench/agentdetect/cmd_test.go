package agentdetect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIdentifyCmd(t *testing.T) {
	leaderJob := func(name string, argv ...string) Job {
		return Job{PGID: 100, Processes: []Process{{PID: 100, Name: name, Argv0: name, Argv: argv}}}
	}
	cases := []struct {
		name string
		job  Job
	}{
		{"cmd binary", leaderJob("cmd", "cmd", "--trust")},
		{"command-code binary", leaderJob("command-code", "command-code")},
		{"commandcode binary", leaderJob("commandcode", "commandcode")},
		{
			"node process.title command-code",
			Job{PGID: 200, Processes: []Process{
				{PID: 200, Name: "node", Argv0: "command-code", Argv: []string{"command-code"}},
			}},
		},
		{
			"node running /opt/homebrew/bin/cmd",
			Job{PGID: 201, Processes: []Process{
				{PID: 201, Name: "node", Argv0: "node", Argv: []string{"node", "/opt/homebrew/bin/cmd", "--trust"}},
			}},
		},
		{
			"node running command-code dist/index.mjs",
			Job{PGID: 202, Processes: []Process{
				{PID: 202, Name: "node", Argv0: "node", Argv: []string{"node", "/opt/homebrew/lib/node_modules/command-code/dist/index.mjs", "--trust"}},
			}},
		},
		{
			"npx running command-code dist/cli.mjs",
			Job{PGID: 203, Processes: []Process{
				{PID: 203, Name: "zsh", Argv0: "zsh", Argv: []string{"zsh"}},
				{PID: 204, Name: "node", Argv0: "node", Argv: []string{"node", "/cache/_npx/123/node_modules/command-code/dist/cli.mjs"}},
			}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			label, pid, ok := Identify(tc.job)
			if !ok {
				t.Fatalf("Identify = not found, want %q", agentCmd)
			}
			if label != agentCmd {
				t.Fatalf("label = %q, want %q", label, agentCmd)
			}
			if pid <= 0 {
				t.Fatalf("pid = %d", pid)
			}
		})
	}
}

func TestDetectCmdFixtures(t *testing.T) {
	cases := []struct {
		file string
		want string
	}{
		{"idle-default.txt", StateIdle},
		{"idle-accept-edits.txt", StateIdle},
		{"idle-plan.txt", StateIdle},
		{"idle-dont-ask.txt", StateIdle},
		{"idle-yolo.txt", StateIdle},
		{"after-edit-allow.txt", StateIdle},
		{"working-crafting.txt", StateWorking},
		{"dialog-shell-permission.txt", StateBlocked},
		{"dialog-edit-permission.txt", StateBlocked},
		{"dialog-question.txt", StateBlocked},
		{"dialog-question-review.txt", StateBlocked},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "cmdchat", "testdata", "screens", tc.file))
			if err != nil {
				t.Fatalf("read fixture %s: %v", tc.file, err)
			}
			got := Detect(agentCmd, Input{Screen: string(raw)})
			if got.State != tc.want || got.Skip {
				t.Fatalf("Detect(%s) = %+v, want state %q skip=false", tc.file, got, tc.want)
			}
		})
	}
}

func TestDetectCmdDialogsAndEdges(t *testing.T) {
	rule := strings.Repeat("─", 80)

	cases := []struct {
		name   string
		screen string
		want   string
	}{
		{
			name: "folder trust dialog",
			screen: strings.Join([]string{
				rule,
				"Do you trust the files in this folder?",
				"/work/project",
				"",
				"Command Code may read files in this folder.",
				"",
				"❯ 1. Yes, proceed",
				"  2. No, exit",
				"",
				"↑/↓ to navigate · enter to select · esc to exit",
			}, "\n"),
			want: StateBlocked,
		},
		{
			name: "exit plan mode dialog",
			screen: strings.Join([]string{
				rule,
				"Exit plan mode and begin implementation?",
				"",
				"❯ 1. Yes, auto-accept edits",
				"     Exit plan mode and implement with accept edits (no permission prompts)",
				"  2. Cancel",
				"     Stay in plan mode — run /plans to annotate or edit the plan anytime",
			}, "\n"),
			want: StateBlocked,
		},
		{
			name: "multi-select question without review chip",
			screen: strings.Join([]string{
				rule,
				"Which checks should run?",
				"",
				"❯ 1. [✔] Lint",
				"  2. [ ] Unit tests",
				"  3. [ ] Type something...",
				"  Submit",
			}, "\n"),
			want: StateBlocked,
		},
		{
			name: "narrow phone working status below 72 cols",
			screen: strings.Join([]string{
				"# Command Code v1.100.3",
				"❯ Run tests",
				"",
				" ◇ Crafting…  42",
				strings.Repeat("─", 48),
				"❯ Ask your question...",
				strings.Repeat("─", 48),
				"  ? for shortcuts",
			}, "\n"),
			want: StateWorking,
		},
		{
			name: "dismissible notice above prompt box stays idle",
			screen: strings.Join([]string{
				"# Command Code v1.100.3",
				"◼ See your year in Command Code · Link ↗ · esc to dismiss",
				rule,
				"❯ Ask your question...",
				rule,
				"  ? for shortcuts · taste on",
			}, "\n"),
			want: StateIdle,
		},
		{
			name: "model picker menu is not blocked",
			screen: strings.Join([]string{
				rule,
				"Select model",
				"❯ 1. deepseek-v4.1-flash",
				"  2. claude-sonnet-4-5",
				"",
				"type to search · ↑/↓ navigate · enter select",
			}, "\n"),
			want: StateIdle,
		},
		{
			name: "providers menu is not blocked",
			screen: strings.Join([]string{
				rule,
				"Choose how you want to use Command Code",
				"❯ 1. Command Code Pro",
				"  2. Bring your own key",
				"",
				"↑/↓ navigate · enter select · esc close",
			}, "\n"),
			want: StateIdle,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Detect(agentCmd, Input{Screen: tc.screen})
			if got.State != tc.want {
				t.Fatalf("Detect = %+v, want %q", got, tc.want)
			}
		})
	}
}
