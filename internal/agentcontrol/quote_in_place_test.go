package agentcontrol

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

func TestInPlaceSentenceTable(t *testing.T) {
	at := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		sentence string
		quote    string
		want     bool
	}{
		{"work original folder", "work in the original folder", "work in the original folder", true},
		{"work original repo", "please work in the original repo", "in the original repo", true},
		{"work original directory", "work directly in the original directory", "original directory", true},
		{"work original checkout", "work in the original checkout", "the original checkout", true},
		{"langsung folder asli", "langsung di folder asli", "langsung di folder asli", true},
		{"langsung repo asli", "kerjakan langsung di repo asli", "langsung di repo asli", true},
		{"di folder asli task", "tolong fix login test di folder asli", "di folder asli", true},
		{"tanpa worktree", "tanpa worktree", "tanpa worktree", true},
		{"tanpa worktree task before", "fix the login test tanpa worktree", "tanpa worktree", true},
		{"tanpa worktree task after comma", "tanpa worktree, fix the login test", "tanpa worktree", true},
		{"no worktree", "no worktree", "no worktree", true},
		{"no separate worktree", "no separate worktree please", "no separate worktree", true},
		{"without a worktree", "work without a worktree", "without a worktree", true},
		{"without worktree task", "fix login without worktree", "without worktree", true},
		{"no worktree option", "please use no worktree for this task", "no worktree", true},
		{"task before in original", "please fix the login test in the original folder", "in the original folder", true},
		{"task before di asli", "tolong kerjakan fix login di folder asli", "di folder asli", true},

		{"this repo", "fix the login test in this repo", "in this repo", false},
		{"this repo alone", "in this repo", "in this repo", false},
		{"the repo", "fix the login test in the repo", "in the repo", false},
		{"repo ini", "fix login test di repo ini", "repo ini", false},
		{"folder ini", "kerjakan di folder ini", "folder ini", false},
		{"here", "work here", "here", false},
		{"here alone", "here", "here", false},
		{"di sini", "kerja di sini", "di sini", false},
		{"di sini alone", "di sini", "di sini", false},
		{"in place", "in place", "in place", false},
		{"put a check in place", "put a check in place", "in place", false},
		{"original folder statement", "the original folder is broken", "original folder", false},
		{"original folder without action", "original folder", "original folder", false},
		{"question this repo", "should I fix it in this repo?", "in this repo", false},
		{"question original folder", "what does work in the original folder mean?", "work in the original folder", false},
		{"question cuci", "apakah langsung di folder asli?", "langsung di folder asli", false},
		{"negation original folder", "do not work in the original folder", "work in the original folder", false},
		{"negation dont", "don't work in the original folder", "work in the original folder", false},
		{"negation jangan", "jangan langsung di folder asli", "langsung di folder asli", false},
		{"negation tidak", "tidak pakai worktree", "worktree", false},
		{"negation no comma", "no, work in the original folder", "work in the original folder", false},
		{"negation never", "never work in the original folder", "work in the original folder", false},
		{"negation stop", "stop using no worktree", "no worktree", false},
		{"condition if", "if possible work in the original folder", "work in the original folder", false},
		{"condition unless", "use no worktree unless it fails", "no worktree", false},
		{"condition kalau", "kalau bisa langsung di folder asli", "langsung di folder asli", false},
		{"condition kecuali", "tanpa worktree kecuali test gagal", "tanpa worktree", false},
		{"condition nanti", "nanti tanpa worktree", "tanpa worktree", false},
		{"quoted", `work "in the original folder"`, "in the original folder", false},
		{"backtick", "use `no worktree`", "no worktree", false},
		{"code fence", "```\nno worktree\n```", "no worktree", false},
		{"quote not present", "work in the original folder", "this repo", false},
		{"fragment quote", "work in the original folder", "orig fold", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := quoteAsksInPlace([]OwnerMessage{{Text: tc.sentence, At: at}}, tc.quote)
			if got != tc.want {
				t.Fatalf("quoteAsksInPlace(%q, %q) = %v, want %v", tc.sentence, tc.quote, got, tc.want)
			}
		})
	}
}

func inPlaceStartCase(t *testing.T, messages []OwnerMessage, quote string) (Result, error) {
	t.Helper()
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	initGitRepo(t, repo)
	cfg := newFakeConfig()
	wb := wbConfig([]string{root}, claudeRow("ask"))
	wb.MaxAgents = 6
	cfg.setAgent("coder", wb)
	owner := newFakeOwnerMessages()
	for _, m := range messages {
		owner.add("ses_1", m.Text, m.At)
	}
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	return svc.Start(context.Background(), Caller{Agent: "coder", Chat: "ses_1"}, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "In place case", Folder: repo,
		Assignment: "fix the login test", InPlaceQuote: quote,
	})
}

func TestInPlaceOrdinaryPhrasesUseWorktree(t *testing.T) {
	at := time.Now()
	cases := []struct {
		sentence string
		quote    string
	}{
		{"fix the login test in this repo", "in this repo"},
		{"put a check in place", "in place"},
		{"fix login test di repo ini", "repo ini"},
		{"kerjakan di folder ini", "folder ini"},
		{"start here please", "here"},
		{"kerja di sini", "di sini"},
		{"fix the login test in the repo", "the repo"},
		{"do not work in the original folder", "work in the original folder"},
		{"should I work in the original folder?", "work in the original folder"},
		{"what does work in the original folder mean?", "work in the original folder"},
		{"if you want, work in the original folder", "work in the original folder"},
		{`work "in the original folder"`, "in the original folder"},
	}
	for _, tc := range cases {
		t.Run(tc.sentence, func(t *testing.T) {
			res, err := inPlaceStartCase(t, []OwnerMessage{{Text: tc.sentence, At: at}}, tc.quote)
			if err != nil {
				t.Fatalf("Start failed instead of using a worktree: %v", err)
			}
			if !res.Worktree {
				t.Fatalf("Worktree = %v folder = %q, want a separate worktree", res.Worktree, res.Folder)
			}
		})
	}
}

func TestInPlaceClearWordsWorkInOriginalFolder(t *testing.T) {
	at := time.Now()
	cases := []struct {
		sentence string
		quote    string
	}{
		{"work in the original folder", "work in the original folder"},
		{"langsung di folder asli", "langsung di folder asli"},
		{"tanpa worktree", "tanpa worktree"},
		{"no worktree", "no worktree"},
		{"please fix the login test in the original folder", "in the original folder"},
		{"fix the login test tanpa worktree", "tanpa worktree"},
	}
	for _, tc := range cases {
		t.Run(tc.sentence, func(t *testing.T) {
			root := t.TempDir()
			repo := filepath.Join(root, "repo")
			initGitRepo(t, repo)
			res, err := inPlaceStartAndFolder(t, tc.sentence, at, tc.quote, repo)
			if err != nil {
				t.Fatalf("Start with clear in-place words: %v", err)
			}
			want := resolvedPath(t, repo)
			if res.Worktree || res.Folder != want {
				t.Fatalf("Worktree = %v folder = %q, want in place %q", res.Worktree, res.Folder, want)
			}
		})
	}
}

func inPlaceStartAndFolder(t *testing.T, sentence string, at time.Time, quote, repo string) (Result, error) {
	t.Helper()
	root := filepath.Dir(repo)
	cfg := newFakeConfig()
	wb := wbConfig([]string{root}, claudeRow("ask"))
	wb.MaxAgents = 6
	cfg.setAgent("coder", wb)
	owner := newFakeOwnerMessages()
	owner.add("ses_1", sentence, at)
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	return svc.Start(context.Background(), Caller{Agent: "coder", Chat: "ses_1"}, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "In place clear", Folder: repo,
		Assignment: "fix the login test", InPlaceQuote: quote,
	})
}

func TestInPlaceNewerNegativeWinsOverEarlierYes(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	initGitRepo(t, repo)
	cfg := newFakeConfig()
	cfg.setAgent("coder", wbConfig([]string{root}, claudeRow("ask")))
	owner := newFakeOwnerMessages()
	owner.add("ses_1", "work in the original folder", t0)
	owner.add("ses_1", "jangan langsung di folder asli", t1)
	coreClient := newFakeCore()
	svc, _ := testService(t, cfg, coreClient, owner, nil)
	res, err := svc.Start(context.Background(), Caller{Agent: "coder", Chat: "ses_1"}, StartInput{
		Agent: core.WorkbenchAgentClaudeCode, Name: "Negative wins", Folder: repo,
		Assignment: "do it", InPlaceQuote: "work in the original folder",
	})
	if err != nil {
		t.Fatalf("Start should fall back to a worktree, not fail: %v", err)
	}
	if !res.Worktree || res.Folder == resolvedPath(t, repo) {
		t.Fatalf("Worktree = %v folder = %q, want a separate worktree", res.Worktree, res.Folder)
	}
	if strings.TrimSpace(res.Folder) == "" {
		t.Fatal("empty worktree folder")
	}
}
