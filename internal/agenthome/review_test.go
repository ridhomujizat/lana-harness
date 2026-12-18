package agenthome

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMarkdownRoundTripAndAutoProtection(t *testing.T) {
	home := t.TempDir()
	path := SharedUser(home)
	original := "# About me\n\nMy name is Ridho. You can call me Ridho.\n\n## Communication\n\n- Prefer Indonesian with English technical terms.\n- Use a casual and friendly tone.\n- Keep answers concise, practical, and informative.\n\n## Personal preferences\n\n- Timezone: Asia/Jakarta.\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}

	// FormatUserMarkdownForEditor preserves natural Markdown verbatim.
	if got := FormatUserMarkdownForEditor(original); got != original {
		t.Fatalf("editor display mutated natural Markdown:\ngot:  %q\nwant: %q", got, original)
	}

	// Adding a valid profile fact appends cleanly with blank line, never §,
	// and preserves all original headings, lists, and whitespace.
	res, err := UpdateUserMarkdown(path, "add", "Please reply in English.", "", UserLimit)
	if err != nil || !res.Changed {
		t.Fatalf("add to natural markdown = %+v, %v", res, err)
	}
	afterAdd, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(afterAdd), Separator) {
		t.Fatalf("natural Markdown must never receive § delimiter:\n%s", afterAdd)
	}
	if !strings.HasPrefix(string(afterAdd), strings.TrimRight(original, "\n")+"\n\nPlease reply in English.\n") {
		t.Fatalf("original Markdown was reformatted:\n%s", afterAdd)
	}

	// Duplicate addition (case/punctuation variation) must be a no-op without rewriting file.
	past := time.Now().Add(-10 * time.Second)
	_ = os.Chtimes(path, past, past)
	infoBefore, _ := os.Stat(path)
	dupRes, err := UpdateUserMarkdown(path, "add", "  please reply in english  ", "", UserLimit)
	if err != nil || dupRes.Changed {
		t.Fatalf("duplicate add = %+v, %v; want Changed=false", dupRes, err)
	}
	infoAfter, _ := os.Stat(path)
	if !infoAfter.ModTime().Equal(infoBefore.ModTime()) {
		t.Fatalf("duplicate no-op rewrote USER.md (mtime changed)")
	}

	// Model-generated replace/remove must NOT overwrite or delete manual headings
	// or unrelated manually authored bullet items.
	if _, err := UpdateUserMarkdown(path, "replace", "My name is Budi.", "Communication", UserLimit); !errors.Is(err, ErrProtectedManualContent) {
		t.Fatalf("replace heading err = %v, want ErrProtectedManualContent", err)
	}
	if _, err := UpdateUserMarkdown(path, "replace", "My name is Budi.", "casual and friendly", UserLimit); !errors.Is(err, ErrProtectedManualContent) {
		t.Fatalf("replace manual bullet err = %v, want ErrProtectedManualContent", err)
	}
	if _, err := UpdateUserMarkdown(path, "remove", "", "casual and friendly", UserLimit); !errors.Is(err, ErrProtectedManualContent) {
		t.Fatalf("remove manual bullet err = %v, want ErrProtectedManualContent", err)
	}

	// Removing the standalone auto-added line removes ONLY that line, preserving the manual doc.
	remRes, err := UpdateUserMarkdown(path, "remove", "", "Please reply in English.", UserLimit)
	if err != nil || !remRes.Changed {
		t.Fatalf("remove standalone line = %+v, %v", remRes, err)
	}
	afterRem, _ := os.ReadFile(path)
	if string(afterRem) != original {
		t.Fatalf("after removing standalone line:\ngot:  %q\nwant: %q", string(afterRem), original)
	}
}

func TestLegacyDelimiterCompatibilityWithoutAutoRewrite(t *testing.T) {
	home := t.TempDir()
	path := SharedUser(home)
	legacy := "Nama saya Ridho.\n§\nJawab dalam bahasa Indonesia.\n"
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-5 * time.Second)
	_ = os.Chtimes(path, past, past)
	statBefore, _ := os.Stat(path)

	// Reading for prompt or editor never rewrites disk.
	entries, err := ReadEntries(path)
	if err != nil || !slices.Equal(entries, []string{"Nama saya Ridho.", "Jawab dalam bahasa Indonesia."}) {
		t.Fatalf("ReadEntries = %#v, %v", entries, err)
	}
	editorText := FormatUserMarkdownForEditor(legacy)
	if strings.Contains(editorText, Separator) {
		t.Fatalf("editor display exposed §: %q", editorText)
	}
	if editorText != "Nama saya Ridho.\n\nJawab dalam bahasa Indonesia." {
		t.Fatalf("editorText = %q", editorText)
	}
	statAfter, _ := os.Stat(path)
	if !statAfter.ModTime().Equal(statBefore.ModTime()) {
		t.Fatal("reading legacy USER.md modified file on disk")
	}
	rawDisk, _ := os.ReadFile(path)
	if string(rawDisk) != legacy {
		t.Fatalf("legacy USER.md mutated on read: %q", rawDisk)
	}
}

func TestDeduplicationAndUnchangedNoWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agents", "coder", "MEMORY.md")
	entries, changed, err := UpdateChanged(path, func(e []string) ([]string, error) {
		return Apply(e, "add", "Use pnpm instead of npm.", "", MemoryLimit)
	})
	if err != nil || !changed || len(entries) != 1 {
		t.Fatalf("first add = %#v, %v, %v", entries, changed, err)
	}

	past := time.Now().Add(-5 * time.Second)
	_ = os.Chtimes(path, past, past)
	statBefore, _ := os.Stat(path)

	// Case, whitespace, punctuation, and bullet variants are deduplicated with zero file write.
	for _, dup := range []string{
		"Use pnpm instead of npm.",
		"  use   pnpm instead of npm  ",
		"- USE PNPM INSTEAD OF NPM!",
	} {
		got, changed, err := UpdateChanged(path, func(e []string) ([]string, error) {
			return Apply(e, "add", dup, "", MemoryLimit)
		})
		if err != nil || changed || len(got) != 1 {
			t.Fatalf("dup %q: got=%#v changed=%v err=%v", dup, got, changed, err)
		}
	}
	statAfter, _ := os.Stat(path)
	if !statAfter.ModTime().Equal(statBefore.ModTime()) {
		t.Fatal("unchanged duplicate adds rewrote MEMORY.md")
	}

	// Unrelated facts are NOT falsely merged.
	got, changed, err := UpdateChanged(path, func(e []string) ([]string, error) {
		return Apply(e, "add", "Use pnpm for web/ui workspace.", "", MemoryLimit)
	})
	if err != nil || !changed || len(got) != 2 {
		t.Fatalf("distinct fact = %#v, %v, %v", got, changed, err)
	}
}

func TestReviewClassifyPreviewBackupCleanupAndRestore(t *testing.T) {
	home := t.TempDir()
	userPath := SharedUser(home)
	syntheticBloated := strings.Join([]string{
		"My name is Ridho.",
		"Prefer Indonesian with English technical terms.",
		"Timezone: Asia/Jakarta.",
		"Always delegate coding tasks to Claude Code CLI.",
		"Use pnpm instead of npm.",
		"Project name: NILA-539 uses Go and Postgres.",
		"Send a daily GitHub report at 07:00.",
		"Temporary: buy USB-C hub tomorrow.",
		"api_key: sk-1234567890abcdef1234",
		"Prefer dark blue charts in slides.",
	}, "\n§\n") + "\n"
	if err := os.WriteFile(userPath, []byte(syntheticBloated), 0o600); err != nil {
		t.Fatal(err)
	}

	plan, err := ReviewUserMemory(home)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.LegacyDelimiters || len(plan.Items) != 10 {
		t.Fatalf("plan = %+v", plan)
	}
	wantCats := map[string]ReviewCategory{
		"u1":  CategoryGlobalProfile,
		"u2":  CategoryGlobalProfile,
		"u3":  CategoryGlobalProfile,
		"u4":  CategoryOperational,
		"u5":  CategoryOperational,
		"u6":  CategoryAgentSpecific,
		"u7":  CategoryScheduledTask,
		"u8":  CategoryTemporary,
		"u9":  CategorySensitive,
		"u10": CategoryAmbiguous,
	}
	for _, item := range plan.Items {
		if want := wantCats[item.ID]; item.Category != want {
			t.Errorf("item %s (%q): category=%s want %s", item.ID, item.Text, item.Category, want)
		}
	}

	validAgents := []string{"coder", "postman"}

	// Moving without explicit destination agent is rejected in preview and apply.
	badDecisions := []ReviewDecision{{ID: "u4", Action: ActionMove}}
	badPreview, err := PreviewUserMemoryCleanup(home, validAgents, badDecisions)
	if err != nil || len(badPreview.Errors) == 0 {
		t.Fatalf("expected validation error when move has no target_agent, got %+v, %v", badPreview, err)
	}
	if _, err := ApplyUserMemoryCleanup(home, validAgents, plan.Version, true, badDecisions); !errors.Is(err, ErrTargetAgentRequired) {
		t.Fatalf("apply without target_agent err = %v, want ErrTargetAgentRequired", err)
	}

	// Apply without explicit confirm=true is rejected.
	decisions := []ReviewDecision{
		{ID: "u1", Action: ActionKeep},
		{ID: "u2", Action: ActionKeep},
		{ID: "u3", Action: ActionKeep},
		{ID: "u4", Action: ActionMove, TargetAgent: "coder"},
		{ID: "u5", Action: ActionMove, TargetAgent: "coder"},
		{ID: "u6", Action: ActionMove, TargetAgent: "coder"},
		{ID: "u7", Action: ActionRemove},
		{ID: "u8", Action: ActionRemove},
		{ID: "u9", Action: ActionRemove},
		{ID: "u10", Action: ActionMove, TargetAgent: "postman"},
	}
	if _, err := ApplyUserMemoryCleanup(home, validAgents, plan.Version, false, decisions); !errors.Is(err, ErrConfirmationMissing) {
		t.Fatalf("apply without confirm err = %v, want ErrConfirmationMissing", err)
	}

	// Preview produces accurate counts and token reduction without modifying disk.
	preview, err := PreviewUserMemoryCleanup(home, validAgents, decisions)
	if err != nil || len(preview.Errors) != 0 {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	if preview.Kept != 3 || preview.Removed != 3 || len(preview.Moved["coder"]) != 3 || len(preview.Moved["postman"]) != 1 {
		t.Fatalf("unexpected preview counts: %+v", preview)
	}
	if preview.EstimatedTokensAfter >= preview.EstimatedTokensBefore {
		t.Fatalf("expected token reduction: before=%d after=%d", preview.EstimatedTokensBefore, preview.EstimatedTokensAfter)
	}

	// Stale version is rejected without changing any file.
	if _, err := ApplyUserMemoryCleanup(home, validAgents, "wrong-version", true, decisions); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("stale version err = %v, want ErrStaleVersion", err)
	}

	// Apply cleanup with explicit confirmation.
	res, err := ApplyUserMemoryCleanup(home, validAgents, plan.Version, true, decisions)
	if err != nil {
		t.Fatalf("apply cleanup: %v", err)
	}
	if res.BackupName == "" || res.Kept != 3 || res.Moved != 4 || res.Removed != 3 {
		t.Fatalf("unexpected cleanup result: %+v", res)
	}

	// Verify cleaned USER.md has no § and only kept profile items.
	cleanedUser, err := os.ReadFile(userPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cleanedUser), Separator) || strings.Contains(string(cleanedUser), "Claude Code") || strings.Contains(string(cleanedUser), "sk-") {
		t.Fatalf("cleaned USER.md still contains unwanted content:\n%s", cleanedUser)
	}
	if !strings.Contains(string(cleanedUser), "My name is Ridho.") {
		t.Fatalf("cleaned USER.md missing kept content:\n%s", cleanedUser)
	}

	// Verify destination agent memories received their explicitly chosen items.
	coderEntries, _ := ReadEntries(Paths(home, "coder").Memory)
	if len(coderEntries) != 3 {
		t.Fatalf("coder entries = %#v, want 3", coderEntries)
	}
	postmanEntries, _ := ReadEntries(Paths(home, "postman").Memory)
	if len(postmanEntries) != 1 || postmanEntries[0] != "Prefer dark blue charts in slides." {
		t.Fatalf("postman entries = %#v", postmanEntries)
	}

	// Verify backup exists and restores USER.md cleanly.
	backups, err := ListUserMemoryBackups(home)
	if err != nil || len(backups) != 1 || backups[0].Name != res.BackupName {
		t.Fatalf("backups = %+v, %v", backups, err)
	}
	restoredVer, err := RestoreUserMemoryBackup(home, res.BackupName, res.Version)
	if err != nil || restoredVer != plan.Version {
		t.Fatalf("restore = %q, %v (want %q)", restoredVer, err, plan.Version)
	}
	restoredBytes, _ := os.ReadFile(userPath)
	if string(restoredBytes) != syntheticBloated {
		t.Fatalf("restored USER.md does not match original")
	}

	// Path traversal in backup name must be rejected.
	if _, err := RestoreUserMemoryBackup(home, "../config.toml", ""); !errors.Is(err, ErrInvalidBackupName) {
		t.Fatalf("traversal restore err = %v, want ErrInvalidBackupName", err)
	}
}

func TestCleanupFailedDestinationWritePreservesSource(t *testing.T) {
	home := t.TempDir()
	userPath := SharedUser(home)
	origUser := "My name is Ridho.\n§\nAlways delegate coding tasks to Claude Code CLI.\n§\nPrefer dark blue slides.\n"
	if err := os.WriteFile(userPath, []byte(origUser), 0o600); err != nil {
		t.Fatal(err)
	}
	plan, err := ReviewUserMemory(home)
	if err != nil {
		t.Fatal(err)
	}

	// Inject a failure on the second destination agent write ("postman") after
	// "coder" already wrote, verifying rollback restores "coder" AND leaves
	// source USER.md completely intact.
	postmanPath := Paths(home, "postman").Memory
	cleanupWriteHook = func(path string, data []byte) error {
		if path == postmanPath {
			return errors.New("simulated disk full")
		}
		return writeBytes(path, data)
	}
	defer func() { cleanupWriteHook = nil }()

	decisions := []ReviewDecision{
		{ID: "u1", Action: ActionKeep},
		{ID: "u2", Action: ActionMove, TargetAgent: "coder"},
		{ID: "u3", Action: ActionMove, TargetAgent: "postman"},
	}
	if _, err := ApplyUserMemoryCleanup(home, []string{"coder", "postman"}, plan.Version, true, decisions); err == nil {
		t.Fatal("expected cleanup to fail when destination write fails")
	}

	// Source USER.md must be 100% unchanged!
	gotUser, _ := os.ReadFile(userPath)
	if string(gotUser) != origUser {
		t.Fatalf("source USER.md was modified despite failed destination write:\n%s", gotUser)
	}
	// Earlier destination ("coder") must be rolled back (did not exist before).
	if _, err := os.Stat(Paths(home, "coder").Memory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("coder MEMORY.md was not rolled back after failure: %v", err)
	}
}

func TestPromoteAgentMemoryToUserSafety(t *testing.T) {
	home := t.TempDir()
	userPath := SharedUser(home)
	memPath := Paths(home, "coder").Memory
	if err := WriteFile(userPath, "# About me\n\nMy name is Ridho."); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(memPath, Join([]string{"Timezone: Asia/Jakarta.", "Use pnpm instead of npm."})); err != nil {
		t.Fatal(err)
	}

	userRaw, _ := os.ReadFile(userPath)
	memRaw, _ := os.ReadFile(memPath)
	res, err := PromoteAgentMemoryToUser(home, "coder", 1, FileVersion(memRaw), FileVersion(userRaw), true)
	if err != nil {
		t.Fatalf("promote: %v", err)
	}
	if len(res.AgentEntries) != 1 || res.AgentEntries[0] != "Use pnpm instead of npm." {
		t.Fatalf("agent entries after promote = %#v", res.AgentEntries)
	}
	if !strings.Contains(res.AboutContent, "Timezone: Asia/Jakarta.") || strings.Contains(res.AboutContent, Separator) {
		t.Fatalf("about content after promote = %q", res.AboutContent)
	}

	// Over-limit USER.md must fail and preserve agent's source entry!
	if err := WriteFile(userPath, strings.Repeat("a", UserLimit)); err != nil {
		t.Fatal(err)
	}
	userRaw, _ = os.ReadFile(userPath)
	memRaw, _ = os.ReadFile(memPath)
	if _, err := PromoteAgentMemoryToUser(home, "coder", 1, FileVersion(memRaw), FileVersion(userRaw), true); !errors.Is(err, ErrOverLimit) {
		t.Fatalf("over-limit promote err = %v, want ErrOverLimit", err)
	}
	remaining, _ := ReadEntries(memPath)
	if len(remaining) != 1 || remaining[0] != "Use pnpm instead of npm." {
		t.Fatalf("source entry lost after failed promote: %#v", remaining)
	}
}

func TestConcurrentUserAndAgentUpdates(t *testing.T) {
	home := t.TempDir()
	userPath := SharedUser(home)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// Distinct safe profile facts written concurrently.
			entry := fmt.Sprintf("My name is Ridho%s.", strings.Repeat("a", i+1))
			if _, err := UpdateUserMarkdown(userPath, "add", entry, "", UserLimit); err != nil {
				t.Errorf("concurrent user add %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	data, err := os.ReadFile(userPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), Separator) {
		t.Fatalf("concurrent natural Markdown adds wrote §:\n%s", data)
	}
	for i := 0; i < 10; i++ {
		want := fmt.Sprintf("My name is Ridho%s.", strings.Repeat("a", i+1))
		if !strings.Contains(string(data), want) {
			t.Fatalf("lost concurrent write %q", want)
		}
	}
}

func TestDeterministicPromptStabilityAndTokenMeasurement(t *testing.T) {
	// Representative synthetic bloated USER.md vs cleaned USER.md.
	bloatedUser := strings.Join([]string{
		"My name is Ridho. You can call me Ridho.",
		"Prefer Indonesian with English technical terms.",
		"Timezone: Asia/Jakarta.",
		"Always delegate coding tasks to Claude Code CLI and run claude -p for redesign tasks.",
		"Use pnpm instead of npm and Nix dev shells when available.",
		"Project NILA-539 uses Go backend with SQLite and React frontend.",
		"Send a daily GitHub status report at 07:00 WIB.",
		"Use the environment token to access the internal billing API.",
		"Temporary: compare MacBook M4 vs ThinkPad X1 before Friday.",
		"Historical task: finished migrating staging DB on 2026-10-12.",
	}, "\n§\n")

	cleanedUser := "# About me\n\nMy name is Ridho. You can call me Ridho.\n\n## Communication\n\n- Prefer Indonesian with English technical terms.\n\n## Personal preferences\n\n- Timezone: Asia/Jakarta."

	postmanPromptBefore := Build(PromptInput{
		Persona:   "You are Postman Creator. You design and manage API collections.",
		User:      Parse(bloatedUser),
		Agent:     "postman-creator",
		Channel:   "web",
		Workspace: "/tmp/ws",
		Now:       time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC),
	})
	postmanPromptAfter := Build(PromptInput{
		Persona:   "You are Postman Creator. You design and manage API collections.",
		User:      Parse(cleanedUser),
		Agent:     "postman-creator",
		Channel:   "web",
		Workspace: "/tmp/ws",
		Now:       time.Date(2026, 12, 17, 10, 5, 0, 0, time.UTC),
	})
	postmanPromptAfterLater := Build(PromptInput{
		Persona:   "You are Postman Creator. You design and manage API collections.",
		User:      Parse(cleanedUser),
		Agent:     "postman-creator",
		Channel:   "web",
		Workspace: "/tmp/ws",
		Now:       time.Date(2026, 12, 18, 22, 30, 0, 0, time.UTC),
	})

	// Stable prompt must be byte-identical across different timestamps when memory is unchanged.
	if postmanPromptAfter != postmanPromptAfterLater {
		t.Fatalf("stable prompt drifted across timestamps:\n1:\n%s\n2:\n%s", postmanPromptAfter, postmanPromptAfterLater)
	}
	// No duplicate # About the user or # Your memory sections.
	if strings.Count(postmanPromptAfter, "# About the user") != 1 {
		t.Fatalf("expected exactly one About the user section:\n%s", postmanPromptAfter)
	}
	// Cleaned prompt must not contain coding/delegation contamination.
	for _, leak := range []string{"Claude Code", "pnpm", "NILA-539", "07:00", "MacBook"} {
		if strings.Contains(postmanPromptAfter, leak) {
			t.Fatalf("cleaned prompt still contains %q", leak)
		}
	}
	// Verify meaningful reduction in global memory size & estimated tokens.
	if EstimateTokens(cleanedUser) >= EstimateTokens(bloatedUser) {
		t.Fatalf("expected token reduction: before=%d after=%d", EstimateTokens(bloatedUser), EstimateTokens(cleanedUser))
	}
	if len(postmanPromptAfter) >= len(postmanPromptBefore) {
		t.Fatalf("expected total system prompt reduction: before=%d after=%d", len(postmanPromptBefore), len(postmanPromptAfter))
	}
	t.Logf("MEASUREMENT global_chars_before=%d global_chars_after=%d est_global_tokens_before=%d est_global_tokens_after=%d total_prompt_chars_before=%d total_prompt_chars_after=%d est_total_prompt_tokens_before=%d est_total_prompt_tokens_after=%d",
		len([]rune(bloatedUser)), len([]rune(cleanedUser)),
		EstimateTokens(bloatedUser), EstimateTokens(cleanedUser),
		len([]rune(postmanPromptBefore)), len([]rune(postmanPromptAfter)),
		EstimateTokens(postmanPromptBefore), EstimateTokens(postmanPromptAfter),
	)
}
