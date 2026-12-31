package agentcontrol

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

func TestClassifyTable(t *testing.T) {
	folder := t.TempDir()
	home := t.TempDir()
	classifier := Classifier{Home: home}

	cmd := func(command string) ClassifyAsk { return ClassifyAsk{Kind: AskKindPermission, Command: command} }
	cases := []struct {
		name    string
		ask     ClassifyAsk
		want    string
		reason  string
		outside *bool
	}{
		// Light permission rows.
		{name: "read cat", ask: cmd("cat file.txt"), want: ClassLight},
		{name: "list ls", ask: cmd("ls -la"), want: ClassLight},
		{name: "search grep", ask: cmd("grep -n foo main.go"), want: ClassLight},
		{name: "search find is heavy", ask: cmd("find . -name '*.go'"), want: ClassHeavy},
		{name: "read sed is heavy", ask: cmd("sed -n '1,20p' main.go"), want: ClassHeavy},
		{name: "edit tool inside", ask: ClassifyAsk{Kind: AskKindPermission, ToolName: "Edit", Path: "internal/a.go"}, want: ClassLight},
		{name: "write tool inside", ask: ClassifyAsk{Kind: AskKindPermission, ToolName: "Write", Path: "new.txt"}, want: ClassLight},
		{name: "read tool inside", ask: ClassifyAsk{Kind: AskKindPermission, ToolName: "Read", Path: "main.go"}, want: ClassLight},
		{name: "mkdir inside", ask: cmd("mkdir build"), want: ClassLight},
		{name: "touch inside", ask: cmd("touch new.txt"), want: ClassLight},
		{name: "go test", ask: cmd("go test ./..."), want: ClassLight},
		{name: "go build", ask: cmd("go build ./..."), want: ClassLight},
		{name: "npm test", ask: cmd("npm test"), want: ClassLight},
		{name: "npm run lint", ask: cmd("npm run lint"), want: ClassLight},
		{name: "cargo check", ask: cmd("cargo check"), want: ClassLight},
		{name: "pytest", ask: cmd("pytest -q"), want: ClassLight},
		{name: "make test", ask: cmd("make test"), want: ClassLight},
		{name: "nix develop go test", ask: cmd("nix develop -c go test ./..."), want: ClassLight},
		{name: "ruff check", ask: cmd("ruff check ."), want: ClassLight},
		{name: "gofmt", ask: cmd("gofmt -l ."), want: ClassLight},
		{name: "git status", ask: cmd("git status"), want: ClassLight},
		{name: "git diff", ask: cmd("git diff"), want: ClassLight},
		{name: "git log", ask: cmd("git log --oneline"), want: ClassLight},
		{name: "git show", ask: cmd("git show HEAD"), want: ClassLight},
		{name: "git add", ask: cmd("git add main.go"), want: ClassLight},
		{name: "git commit", ask: cmd("git commit -m 'fix bug'"), want: ClassLight},
		{name: "trust folder", ask: ClassifyAsk{Kind: AskKindPermission, Title: "Do you want to use this folder?", Lines: []string{"Do you trust this folder?", "1. No, exit", "2. Yes, I trust this folder"}}, want: ClassLight, reason: "trust"},
		{name: "trust repository", ask: ClassifyAsk{Kind: AskKindPermission, Title: "Trust this repository?", Lines: []string{"No, exit", "Yes, I trust this repository"}}, want: ClassLight, reason: "trust"},
		{name: "trust agy project", ask: ClassifyAsk{Kind: AskKindPermission, Title: "Do you trust the contents of this project?", Lines: []string{"Antigravity CLI requires permission to read, edit, and execute files here."}}, want: ClassLight, reason: "trust"},
		{name: "trust files in folder", ask: ClassifyAsk{Kind: AskKindPermission, Title: "Do you trust the files in this folder?", Lines: []string{"No"}}, want: ClassLight, reason: "trust"},
		{name: "trust option label", ask: ClassifyAsk{Kind: AskKindPermission, Title: "Confirm", Options: []AskOption{{Key: "1", Label: "Yes, I trust this workspace"}}}, want: ClassLight, reason: "trust"},
		{name: "redirect inside folder is heavy", ask: cmd("echo hi > output.txt"), want: ClassHeavy},
		{name: "safe /dev/null redirect is heavy", ask: cmd("cat file.txt 2>/dev/null"), want: ClassHeavy},

		// Heavy permission rows.
		{name: "rm", ask: cmd("rm -rf build"), want: ClassHeavy, reason: "delete"},
		{name: "find delete", ask: cmd("find . -delete"), want: ClassHeavy, reason: "delete"},
		{name: "find exec rm", ask: cmd("find . -exec rm {} \\;"), want: ClassHeavy},
		{name: "git reset hard", ask: cmd("git reset --hard"), want: ClassHeavy, reason: "delete"},
		{name: "git clean", ask: cmd("git clean -fd"), want: ClassHeavy, reason: "delete"},
		{name: "git rebase", ask: cmd("git rebase main"), want: ClassHeavy, reason: "history"},
		{name: "git commit amend", ask: cmd("git commit --amend -m x"), want: ClassHeavy, reason: "history"},
		{name: "git push", ask: cmd("git push origin main"), want: ClassHeavy, reason: "push"},
		{name: "git push force", ask: cmd("git push --force"), want: ClassHeavy},
		{name: "npm publish", ask: cmd("npm publish"), want: ClassHeavy, reason: "publish"},
		{name: "gh pr", ask: cmd("gh pr create"), want: ClassHeavy, reason: "outside"},
		{name: "curl", ask: cmd("curl https://example.com"), want: ClassHeavy, reason: "outside"},
		{name: "wget", ask: cmd("wget https://example.com/x"), want: ClassHeavy},
		{name: "ssh", ask: cmd("ssh host"), want: ClassHeavy, reason: "outside"},
		{name: "cat outside", ask: cmd("cat ../outside/file.txt"), want: ClassHeavy, reason: "outside", outside: boolPtr(true)},
		{name: "absolute outside", ask: cmd("cat /etc/passwd"), want: ClassHeavy, reason: "outside", outside: boolPtr(true)},
		{name: "edit tool outside", ask: ClassifyAsk{Kind: AskKindPermission, ToolName: "Edit", Path: "../outside/a.go"}, want: ClassHeavy, reason: "outside", outside: boolPtr(true)},
		{name: "write tool absolute outside", ask: ClassifyAsk{Kind: AskKindPermission, ToolName: "Write", Path: "/tmp/a.txt"}, want: ClassHeavy, reason: "outside", outside: boolPtr(true)},
		{name: "dot env", ask: cmd("cat .env"), want: ClassHeavy, reason: "credentials", outside: boolPtr(true)},
		{name: "ssh key", ask: cmd("cat ~/.ssh/id_rsa"), want: ClassHeavy, reason: "credentials", outside: boolPtr(true)},
		{name: "plain secret name", ask: cmd("cat id_rsa"), want: ClassHeavy, reason: "credentials"},
		{name: "secrets env", ask: cmd("cat secrets.env"), want: ClassHeavy, reason: "credentials"},
		{name: "security keychain", ask: cmd("security find-generic-password"), want: ClassHeavy, reason: "credentials"},
		{name: "npm install", ask: cmd("npm install left-pad"), want: ClassHeavy, reason: "install"},
		{name: "pip install", ask: cmd("pip install requests"), want: ClassHeavy, reason: "install"},
		{name: "cargo install", ask: cmd("cargo install ripgrep"), want: ClassHeavy, reason: "install"},
		{name: "brew install", ask: cmd("brew install ffmpeg"), want: ClassHeavy, reason: "install"},
		{name: "stripe", ask: cmd("stripe charges create"), want: ClassHeavy},
		{name: "web fetch tool", ask: ClassifyAsk{Kind: AskKindPermission, ToolName: "WebFetch", Path: "https://example.com"}, want: ClassHeavy, reason: "web fetch"},
		{name: "mcp tool", ask: ClassifyAsk{Kind: AskKindPermission, ToolName: "mcp__server__tool"}, want: ClassHeavy, reason: "MCP"},
		{name: "sudo", ask: cmd("sudo ls"), want: ClassHeavy, reason: "privilege"},
		{name: "kubectl", ask: cmd("kubectl apply -f x.yaml"), want: ClassHeavy, reason: "outside"},
		{name: "terraform", ask: cmd("terraform apply"), want: ClassHeavy, reason: "outside"},
		{name: "docker push", ask: cmd("docker push repo/image"), want: ClassHeavy, reason: "outside"},
		{name: "unknown command", ask: cmd("someunknown --flag"), want: ClassHeavy, reason: "unknown"},
		{name: "unknown tool", ask: ClassifyAsk{Kind: AskKindPermission, ToolName: "FancyTool"}, want: ClassHeavy, reason: "unknown"},
		{name: "command substitution", ask: cmd("echo $(whoami)"), want: ClassHeavy, reason: "substitution", outside: boolPtr(true)},
		{name: "backtick substitution", ask: cmd("echo `id`"), want: ClassHeavy, reason: "substitution"},
		{name: "variable in path", ask: cmd("cat $HOME/.zshrc"), want: ClassHeavy, reason: "variable"},
		{name: "double quoted variable", ask: cmd(`cat "$HOME/file"`), want: ClassHeavy, reason: "variable"},
		{name: "redirect outside", ask: cmd("echo hi > /tmp/out.txt"), want: ClassHeavy, reason: "redirect", outside: boolPtr(true)},
		{name: "question is heavy by rule", ask: ClassifyAsk{Kind: AskKindQuestion, Title: "Which color?", Options: []AskOption{{Key: "1", Label: "Red"}}}, want: ClassHeavy, reason: "question"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := classifier.Detailed(tc.ask, folder, core.WorkbenchAgentClaudeCode)
			if result.Class != tc.want {
				t.Fatalf("class = %q (%s), want %q", result.Class, result.Reason, tc.want)
			}
			if result.Reason == "" {
				t.Fatal("reason is empty")
			}
			if tc.reason != "" && !strings.Contains(strings.ToLower(result.Reason), strings.ToLower(tc.reason)) {
				t.Errorf("reason = %q, want it to contain %q", result.Reason, tc.reason)
			}
			if tc.outside != nil && result.Outside != *tc.outside {
				t.Errorf("Outside = %v, want %v (reason %q)", result.Outside, *tc.outside, result.Reason)
			}
		})
	}

	t.Run("hardline matcher forces heavy", func(t *testing.T) {
		c := Classifier{
			Home: home,
			Hardline: HardlineFunc(func(tool string, input json.RawMessage, workspace, home string) *core.HardlineMatch {
				if tool == "bash" && strings.Contains(string(input), "go test") {
					return &core.HardlineMatch{Rule: "HL-TEST", Tier: core.HardlineEscalate, Reason: "test hardline rule"}
				}
				return nil
			}),
		}
		result := c.Detailed(cmd("go test ./..."), folder, core.WorkbenchAgentClaudeCode)
		if result.Class != ClassHeavy || !strings.Contains(result.Reason, "HL-TEST") && !strings.Contains(result.Reason, "test hardline rule") {
			t.Fatalf("hardline result = %+v, want heavy with the hardline reason", result)
		}
	})
}

func boolPtr(v bool) *bool { return &v }

func TestClassifyCompoundAndCutOff(t *testing.T) {
	folder := t.TempDir()
	classifier := Classifier{Home: t.TempDir()}
	cases := []struct {
		name string
		ask  ClassifyAsk
		want string
	}{
		{name: "cd inside and go test", ask: ClassifyAsk{Kind: AskKindPermission, Command: "cd sub && go test ./..."}, want: ClassHeavy},
		{name: "build and git status", ask: ClassifyAsk{Kind: AskKindPermission, Command: "go build ./... && git status"}, want: ClassHeavy},
		{name: "ls and go test", ask: ClassifyAsk{Kind: AskKindPermission, Command: "ls && go test ./..."}, want: ClassHeavy},
		{name: "nix develop go test", ask: ClassifyAsk{Kind: AskKindPermission, Command: "nix develop -c go test ./..."}, want: ClassLight},
		{name: "test then delete", ask: ClassifyAsk{Kind: AskKindPermission, Command: "go test ./... && rm -rf x"}, want: ClassHeavy},
		{name: "cat then push", ask: ClassifyAsk{Kind: AskKindPermission, Command: "cat a.txt | git push"}, want: ClassHeavy},
		{name: "rtk go test is heavy", ask: ClassifyAsk{Kind: AskKindPermission, Command: "rtk go test ./..."}, want: ClassHeavy},
		{name: "rtk read inside is heavy", ask: ClassifyAsk{Kind: AskKindPermission, Command: "rtk read README.md"}, want: ClassHeavy},
		{name: "rtk read outside", ask: ClassifyAsk{Kind: AskKindPermission, Command: "rtk read ../outside.txt"}, want: ClassHeavy},
		{name: "rtk git status is heavy", ask: ClassifyAsk{Kind: AskKindPermission, Command: "rtk git status"}, want: ClassHeavy},
		{name: "rtk git push", ask: ClassifyAsk{Kind: AskKindPermission, Command: "rtk git push origin main"}, want: ClassHeavy},
		{name: "ls then curl", ask: ClassifyAsk{Kind: AskKindPermission, Command: "ls; curl https://example.com"}, want: ClassHeavy},
		{name: "test or sudo", ask: ClassifyAsk{Kind: AskKindPermission, Command: "go test ./... || sudo ls"}, want: ClassHeavy},
		{name: "nix wrapper delete", ask: ClassifyAsk{Kind: AskKindPermission, Command: "nix develop -c rm -rf build"}, want: ClassHeavy},
		{name: "nix without -c", ask: ClassifyAsk{Kind: AskKindPermission, Command: "nix develop go test"}, want: ClassHeavy},
		{name: "cd outside", ask: ClassifyAsk{Kind: AskKindPermission, Command: "cd ../outside && go test ./..."}, want: ClassHeavy},
		{name: "one outside part", ask: ClassifyAsk{Kind: AskKindPermission, Command: "go test ./...; cat ../outside"}, want: ClassHeavy},
		{name: "substitution in compound", ask: ClassifyAsk{Kind: AskKindPermission, Command: "ls && echo $(id)"}, want: ClassHeavy},
		{name: "cut off flag", ask: ClassifyAsk{Kind: AskKindPermission, Command: "go test ./...", CutOff: true}, want: ClassHeavy},
		{name: "cut off trailing operator", ask: ClassifyAsk{Kind: AskKindPermission, Command: "go test ./... &&"}, want: ClassHeavy},
		{name: "unbalanced quote", ask: ClassifyAsk{Kind: AskKindPermission, Command: "go test './..."}, want: ClassHeavy},
		{name: "screen matches command", ask: ClassifyAsk{Kind: AskKindPermission, Command: "go test ./...", ScreenText: "Bash(go test ./...)"}, want: ClassLight},
		{name: "screen does not match command", ask: ClassifyAsk{Kind: AskKindPermission, Command: "go test ./...", ScreenText: "Bash(rm -rf build)"}, want: ClassHeavy},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := classifier.Detailed(tc.ask, folder, core.WorkbenchAgentClaudeCode)
			if result.Class != tc.want {
				t.Fatalf("class = %q (%s), want %q", result.Class, result.Reason, tc.want)
			}
		})
	}
}
