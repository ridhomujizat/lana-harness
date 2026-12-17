package agenthome

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/secretlike"
)

// ReviewCategory classifies one item found in shared USER.md.
type ReviewCategory string

const (
	CategoryGlobalProfile ReviewCategory = "global_profile"
	CategoryOperational   ReviewCategory = "operational_instruction"
	CategoryAgentSpecific ReviewCategory = "agent_specific"
	CategoryScheduledTask ReviewCategory = "scheduled_task"
	CategoryTemporary     ReviewCategory = "temporary"
	CategorySensitive     ReviewCategory = "sensitive"
	CategoryAmbiguous     ReviewCategory = "ambiguous"
)

// ReviewAction describes the proposed or confirmed cleanup action for an item.
type ReviewAction string

const (
	ActionKeep   ReviewAction = "keep"
	ActionMove   ReviewAction = "move"
	ActionRemove ReviewAction = "remove"
	ActionReview ReviewAction = "review"
)

// Errors returned by review/cleanup operations.
var (
	ErrStaleVersion        = errors.New("memory changed since it was loaded")
	ErrConfirmationMissing = errors.New("explicit confirmation is required before applying cleanup")
	ErrTargetAgentRequired = errors.New("a destination agent must be explicitly selected for moved items")
	ErrUnknownAgent        = errors.New("unknown destination agent")
	ErrInvalidBackupName   = errors.New("invalid backup name")
)

// ReviewItem is one reviewable entry extracted from USER.md.
type ReviewItem struct {
	ID             string         `json:"id"`
	Text           string         `json:"text"`
	Section        string         `json:"section,omitempty"`
	Category       ReviewCategory `json:"category"`
	ProposedAction ReviewAction   `json:"proposed_action"`
	Reason         string         `json:"reason"`
	Sensitive      bool           `json:"sensitive"`
}

// ReviewDecision is the user's explicit choice for one review item.
type ReviewDecision struct {
	ID          string       `json:"id"`
	Action      ReviewAction `json:"action"`
	TargetAgent string       `json:"target_agent,omitempty"`
}

// ReviewPlan is the deterministic analysis of USER.md without modifying disk.
type ReviewPlan struct {
	Version               string                 `json:"version"`
	Items                 []ReviewItem           `json:"items"`
	LegacyDelimiters      bool                   `json:"legacy_delimiters"`
	CharactersBefore      int                    `json:"characters_before"`
	EstimatedTokensBefore int                    `json:"estimated_tokens_before"`
	Summary               map[ReviewCategory]int `json:"summary"`
}

// CleanupPreview shows what would change before applying a cleanup plan.
type CleanupPreview struct {
	Version               string              `json:"version"`
	AboutYouAfter         string              `json:"about_you_after"`
	CharactersBefore      int                 `json:"characters_before"`
	CharactersAfter       int                 `json:"characters_after"`
	EstimatedTokensBefore int                 `json:"estimated_tokens_before"`
	EstimatedTokensAfter  int                 `json:"estimated_tokens_after"`
	Kept                  int                 `json:"kept"`
	Moved                 map[string][]string `json:"moved"`
	Removed               int                 `json:"removed"`
	Errors                []string            `json:"errors,omitempty"`
}

// CleanupResult summarizes an applied global memory cleanup.
type CleanupResult struct {
	Version          string `json:"version"`
	BackupName       string `json:"backup"`
	Kept             int    `json:"kept"`
	Moved            int    `json:"moved"`
	Removed          int    `json:"removed"`
	CharactersBefore int    `json:"characters_before"`
	CharactersAfter  int    `json:"characters_after"`
}

// BackupInfo describes one recoverable USER.md backup.
type BackupInfo struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"created_at"`
}

// FileVersion returns the SHA-256 hex digest of raw file bytes, matching the
// optimistic concurrency version used by the web API.
func FileVersion(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// EstimateTokens provides a lightweight deterministic token estimate (~4 runes
// per token) for preview and reporting without any external model call.
func EstimateTokens(text string) int {
	runes := utf8.RuneCountInString(strings.TrimSpace(text))
	if runes == 0 {
		return 0
	}
	return (runes + 3) / 4
}

// reviewNode represents either a structural Markdown heading or a reviewable
// item so cleaned natural Markdown preserves headings and formatting cleanly.
type reviewNode struct {
	isHeading bool
	heading   string
	item      ReviewItem
	rawBlock  string
}

var (
	numberedListRE = regexp.MustCompile(`^\s*\d+[.)]\s+`)
	timeOfDayRE    = regexp.MustCompile(`\b(?:[01]?\d|2[0-3]):[0-5]\d\b`)
	backupNameRE   = regexp.MustCompile(`^USER\.md\.[A-Za-z0-9._-]+\.bak$`)
)

// parseUserReviewNodes extracts ordered structural headings and reviewable
// items from USER.md without altering the file.
func parseUserReviewNodes(raw string) []reviewNode {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	if HasLegacySeparator(raw) {
		entries := Parse(raw)
		nodes := make([]reviewNode, 0, len(entries))
		for i, entry := range entries {
			cat, action, reason, sensitive := ClassifyUserMemoryItem(entry)
			nodes = append(nodes, reviewNode{
				rawBlock: entry,
				item: ReviewItem{
					ID:             fmt.Sprintf("u%d", i+1),
					Text:           entry,
					Category:       cat,
					ProposedAction: action,
					Reason:         reason,
					Sensitive:      sensitive,
				},
			})
		}
		return nodes
	}

	normalized := strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(normalized, "\n")
	var nodes []reviewNode
	currentSection := ""
	nextID := 1

	addItem := func(text, rawBlock string) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		cat, action, reason, sensitive := ClassifyUserMemoryItem(text)
		nodes = append(nodes, reviewNode{
			rawBlock: rawBlock,
			item: ReviewItem{
				ID:             fmt.Sprintf("u%d", nextID),
				Text:           text,
				Section:        currentSection,
				Category:       cat,
				ProposedAction: action,
				Reason:         reason,
				Sensitive:      sensitive,
			},
		})
		nextID++
	}

	i := 0
	for i < len(lines) {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			i++
			continue
		}
		if isMarkdownHeading(line) {
			currentSection = strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
			nodes = append(nodes, reviewNode{
				isHeading: true,
				heading:   strings.TrimRight(line, " \t"),
				rawBlock:  strings.TrimRight(line, " \t"),
			})
			i++
			continue
		}
		if isListLine(line) {
			block := []string{strings.TrimRight(line, " \t")}
			i++
			for i < len(lines) {
				next := lines[i]
				if strings.TrimSpace(next) == "" || isMarkdownHeading(next) || isListLine(next) {
					break
				}
				if strings.HasPrefix(next, "  ") || strings.HasPrefix(next, "\t") {
					block = append(block, strings.TrimRight(next, " \t"))
					i++
					continue
				}
				break
			}
			rawBlock := strings.Join(block, "\n")
			_, body := splitBulletPrefix(block[0])
			if len(block) > 1 {
				rest := make([]string, 0, len(block)-1)
				for _, l := range block[1:] {
					rest = append(rest, strings.TrimSpace(l))
				}
				body = body + "\n" + strings.Join(rest, "\n")
			}
			addItem(body, rawBlock)
			continue
		}
		// Paragraph block until blank line, heading, or list item.
		block := []string{strings.TrimRight(line, " \t")}
		i++
		for i < len(lines) {
			next := lines[i]
			if strings.TrimSpace(next) == "" || isMarkdownHeading(next) || isListLine(next) {
				break
			}
			block = append(block, strings.TrimRight(next, " \t"))
			i++
		}
		rawBlock := strings.Join(block, "\n")
		addItem(rawBlock, rawBlock)
	}
	return nodes
}

func isListLine(line string) bool {
	trimmed := strings.TrimLeft(line, " \t")
	if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, "+ ") {
		return true
	}
	return numberedListRE.MatchString(line)
}

var (
	sensitiveCues = []string{
		"password", "passwd", "passphrase", "pin ", "cvv", "credit card", "kartu kredit",
		"bank account", "nomor rekening", "no rekening", "rekening", "ktp", "nik ", "npwp",
		"ssn", "social security", "salary", "gaji", "anggaran akuisisi", "acquisition budget",
		"private key", "secret key", "access token", "refresh token", "bearer ", "api key",
		"api_key", "auth token", "client secret", "otp", "credential", "kredensial", "rahasia",
	}
	scheduledCues = []string{
		"daily ", " daily", "every day", "every morning", "every evening", "every night",
		"every week", "weekly ", " weekly", "monthly ", " monthly",
		"setiap hari", "setiap pagi", "setiap malam", "setiap minggu", "setiap bulan",
		"laporan harian", "ringkasan harian", "scheduled", "schedule ", "jadwal ", "cron",
	}
	operationalCues = []string{
		"claude code", "claude -p", "codex", "orchestrator", "delegate", "delegasi",
		"pnpm", "npm", "yarn", "bun", "nix ", "flake.nix", "docker", "kubectl", "kubernetes",
		"go test", "pytest", "vitest", "regression test", "unit test", "integration test",
		"pull request", "git commit", "git push", "branch", "deploy", "deployment",
		"job_output", "tool_search", "mcp ", "internal api", "environment token",
		"env token", "coding task", "coding tasks", "redesign task", "redesign tasks",
		"workflow", "bash ", "curl ", "ssh ", "linter", "golangci",
	}
	agentSpecificCues = []string{
		"project ", "project:", "proyek ", "proyek:", "client ", "client:", "klien ", "klien:",
		"repo ", "repository", "codebase", "workspace", "database", "postgres", "sqlite",
		"mysql", "redis", "sql", "golang", "typescript", "javascript", "python", "rust",
		"bahasa pemrograman", "programming language", "language: go", "language: sql",
		"language: python", "language: rust", "language: typescript",
		"kontrak", "contract", "dokumen ", "laporan proyek", "endpoint", "server ",
		"staging", "production", "backend", "frontend", "microservic",
	}
	temporaryCues = []string{
		"temporary", "sementara", "for now", "untuk sekarang", "untuk hari ini",
		"hari ini", "besok", "tomorrow", "yesterday", "kemarin", "this week", "minggu ini",
		"last week", "minggu lalu", "one-off", "sekali ini", "todo", "to-do",
		"currently working on", "sedang mengerjakan", "beli ", "membeli ", "purchase ",
		"purchasing ", "shopping", "order ", "pesanan ", "bought ", "beli laptop",
	}
	profilePreferenceCues = []string{
		"timezone", "time zone", "zona waktu", "asia/jakarta", "utc+", "utc-",
		"casual and friendly", "casual tone", "friendly tone", "keep answers concise",
		"practical, and informative", "english technical terms", "istilah teknis",
		"bahasa santai", "santai dan ramah", "ringkas dan praktis", "pronouns",
		"prefer indonesian", "prefer english", "prefers indonesian", "prefers english",
	}
)

// ClassifyUserMemoryItem deterministically classifies one item from USER.md
// into a review category and proposed action without making any LLM calls.
// Destination agents are never guessed.
func ClassifyUserMemoryItem(text string) (category ReviewCategory, action ReviewAction, reason string, sensitive bool) {
	trimmed := strings.TrimSpace(text)
	lower := strings.ToLower(trimmed)

	// 1. Sensitive / credentials / financial / PII.
	if secretlike.Match(trimmed) || containsAnyPhrase(lower, sensitiveCues) {
		return CategorySensitive, ActionRemove, "Contains sensitive, financial, or credential-like information that should not be shared across all agents.", true
	}

	// 2. Scheduled or recurring task instructions.
	if containsAnyPhrase(lower, scheduledCues) || (timeOfDayRE.MatchString(lower) && containsAnyWord(lower, "send", "report", "kirim", "laporan", "remind", "run", "check", "daily", "every", "setiap")) {
		return CategoryScheduledTask, ActionReview, "Looks like a scheduled or recurring task instruction rather than a global user profile.", false
	}

	// 3. Operational / coding / delegation / tooling instructions.
	if containsAnyPhrase(lower, operationalCues) {
		return CategoryOperational, ActionMove, "Contains operational, coding, or delegation instructions that can contaminate unrelated agents if kept global.", false
	}

	// 4. Agent-specific project, client, or technical stack knowledge.
	if containsCodeIdentifier(trimmed) || containsAnyPhrase(lower, agentSpecificCues) {
		return CategoryAgentSpecific, ActionMove, "Contains project, client, or technical context specific to one agent or domain.", false
	}

	// 5. Temporary or historical one-off items.
	if containsAnyPhrase(lower, temporaryCues) {
		return CategoryTemporary, ActionRemove, "Looks like temporary, purchasing, or historical task information.", false
	}

	// 6. Clean global personal profile facts or benign communication preferences.
	if IsSharedUserMemory(trimmed) || containsAnyPhrase(lower, profilePreferenceCues) {
		return CategoryGlobalProfile, ActionKeep, "Personal identity, language, or general communication preference suitable for all agents.", false
	}

	// 7. Anything ambiguous requires explicit manual review.
	return CategoryAmbiguous, ActionReview, "Unclear whether this applies to all agents or a specific agent; review manually.", false
}

func containsAnyPhrase(lower string, phrases []string) bool {
	for _, phrase := range phrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

func containsAnyWord(lower string, words ...string) bool {
	fields := strings.FieldsFunc(lower, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
	for _, f := range fields {
		for _, w := range words {
			if f == w {
				return true
			}
		}
	}
	return false
}

// ReviewUserMemory inspects $LANA_HOME/USER.md deterministically and returns a
// ReviewPlan without modifying any file on disk.
func ReviewUserMemory(lanaHome string) (ReviewPlan, error) {
	path := SharedUser(lanaHome)
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ReviewPlan{}, err
	}
	return ReviewUserMemoryContent(data), nil
}

// ReviewUserMemoryContent classifies raw USER.md bytes deterministically.
func ReviewUserMemoryContent(data []byte) ReviewPlan {
	raw := string(data)
	nodes := parseUserReviewNodes(raw)
	items := make([]ReviewItem, 0, len(nodes))
	summary := map[ReviewCategory]int{}
	for _, node := range nodes {
		if node.isHeading {
			continue
		}
		items = append(items, node.item)
		summary[node.item.Category]++
	}
	return ReviewPlan{
		Version:               FileVersion(data),
		Items:                 items,
		LegacyDelimiters:      HasLegacySeparator(raw),
		CharactersBefore:      utf8.RuneCountInString(raw),
		EstimatedTokensBefore: EstimateTokens(raw),
		Summary:               summary,
	}
}

// PreviewUserMemoryCleanup computes the exact resulting About you Markdown and
// per-agent moves for the given decisions without writing any files.
func PreviewUserMemoryCleanup(lanaHome string, validAgents []string, decisions []ReviewDecision) (CleanupPreview, error) {
	path := SharedUser(lanaHome)
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return CleanupPreview{}, err
	}
	return PreviewUserMemoryCleanupContent(data, validAgents, decisions), nil
}

// PreviewUserMemoryCleanupContent computes a CleanupPreview against raw bytes.
func PreviewUserMemoryCleanupContent(data []byte, validAgents []string, decisions []ReviewDecision) CleanupPreview {
	raw := string(data)
	nodes := parseUserReviewNodes(raw)
	validSet := make(map[string]bool, len(validAgents))
	for _, name := range validAgents {
		validSet[name] = true
	}

	decisionByID := make(map[string]ReviewDecision, len(decisions))
	var validationErrors []string
	for _, dec := range decisions {
		if _, dup := decisionByID[dec.ID]; dup {
			validationErrors = append(validationErrors, fmt.Sprintf("duplicate decision for %s", dec.ID))
			continue
		}
		decisionByID[dec.ID] = dec
	}

	itemIDs := make(map[string]ReviewItem, len(nodes))
	for _, node := range nodes {
		if !node.isHeading {
			itemIDs[node.item.ID] = node.item
		}
	}
	for _, dec := range decisions {
		if _, ok := itemIDs[dec.ID]; !ok {
			validationErrors = append(validationErrors, fmt.Sprintf("unknown item %s", dec.ID))
		}
	}

	moved := map[string][]string{}
	keptFlags := make([]bool, len(nodes))
	keptCount := 0
	removedCount := 0

	for i, node := range nodes {
		if node.isHeading {
			continue
		}
		dec, hasDecision := decisionByID[node.item.ID]
		action := ActionKeep
		targetAgent := ""
		if hasDecision {
			action = dec.Action
			targetAgent = strings.TrimSpace(dec.TargetAgent)
		}
		switch action {
		case ActionKeep, ActionReview, "":
			keptFlags[i] = true
			keptCount++
		case ActionRemove:
			removedCount++
		case ActionMove:
			if targetAgent == "" {
				validationErrors = append(validationErrors, fmt.Sprintf("item %s requires an explicit destination agent", node.item.ID))
				keptFlags[i] = true
				keptCount++
				continue
			}
			if !ValidName(targetAgent) || !validSet[targetAgent] {
				validationErrors = append(validationErrors, fmt.Sprintf("item %s targets unknown agent %q", node.item.ID, targetAgent))
				keptFlags[i] = true
				keptCount++
				continue
			}
			if secretlike.Match(node.item.Text) {
				validationErrors = append(validationErrors, fmt.Sprintf("item %s contains a secret and cannot be moved to an agent; remove or edit it manually", node.item.ID))
				keptFlags[i] = true
				keptCount++
				continue
			}
			moved[targetAgent] = append(moved[targetAgent], node.item.Text)
		default:
			validationErrors = append(validationErrors, fmt.Sprintf("item %s has invalid action %q", node.item.ID, action))
			keptFlags[i] = true
			keptCount++
		}
	}

	after := renderKeptMarkdown(nodes, keptFlags)
	return CleanupPreview{
		Version:               FileVersion(data),
		AboutYouAfter:         after,
		CharactersBefore:      utf8.RuneCountInString(raw),
		CharactersAfter:       utf8.RuneCountInString(after),
		EstimatedTokensBefore: EstimateTokens(raw),
		EstimatedTokensAfter:  EstimateTokens(after),
		Kept:                  keptCount,
		Moved:                 moved,
		Removed:               removedCount,
		Errors:                validationErrors,
	}
}

// renderKeptMarkdown rebuilds clean natural Markdown from the kept nodes,
// omitting headings whose child items were all moved or removed.
func renderKeptMarkdown(nodes []reviewNode, keptFlags []bool) string {
	if len(nodes) == 0 {
		return ""
	}
	// Decide which headings still own at least one kept item before the next
	// heading of equal or higher level (or any kept item before the next heading).
	keepNode := make([]bool, len(nodes))
	copy(keepNode, keptFlags)
	for i := range nodes {
		if !nodes[i].isHeading {
			continue
		}
		myLevel := headingLevel(nodes[i].heading)
		for j := i + 1; j < len(nodes); j++ {
			if nodes[j].isHeading {
				if headingLevel(nodes[j].heading) <= myLevel {
					break
				}
				continue
			}
			if keptFlags[j] {
				keepNode[i] = true
				break
			}
		}
	}

	var out strings.Builder
	prevWasList := false
	wroteAny := false
	for i, node := range nodes {
		if !keepNode[i] {
			continue
		}
		block := node.rawBlock
		isList := !node.isHeading && isListLine(block)
		if wroteAny {
			if prevWasList && isList {
				out.WriteByte('\n')
			} else {
				out.WriteString("\n\n")
			}
		}
		out.WriteString(block)
		wroteAny = true
		prevWasList = isList
	}
	return out.String()
}

func headingLevel(line string) int {
	trimmed := strings.TrimSpace(line)
	n := 0
	for n < len(trimmed) && trimmed[n] == '#' {
		n++
	}
	return n
}

// BackupsDir returns the directory where recoverable USER.md backups are stored.
func BackupsDir(lanaHome string) string {
	return filepath.Join(lanaHome, "backups")
}

// BackupUserMemory creates a recoverable mode-0600 backup of USER.md before
// cleanup. It returns the backup basename.
func BackupUserMemory(lanaHome string, raw []byte) (string, error) {
	dir := BackupsDir(lanaHome)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
	name := fmt.Sprintf("USER.md.%s.bak", stamp)
	target := filepath.Join(dir, name)
	for i := 1; ; i++ {
		if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
			break
		}
		name = fmt.Sprintf("USER.md.%s-%d.bak", stamp, i)
		target = filepath.Join(dir, name)
	}
	if err := writeBytes(target, raw); err != nil {
		return "", err
	}
	return name, nil
}

// ListUserMemoryBackups returns recoverable USER.md backups, newest first.
func ListUserMemoryBackups(lanaHome string) ([]BackupInfo, error) {
	dir := BackupsDir(lanaHome)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	backups := make([]BackupInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !backupNameRE.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		backups = append(backups, BackupInfo{
			Name:      entry.Name(),
			Size:      info.Size(),
			CreatedAt: info.ModTime().UnixMilli(),
		})
	}
	sort.Slice(backups, func(i, j int) bool {
		if backups[i].CreatedAt != backups[j].CreatedAt {
			return backups[i].CreatedAt > backups[j].CreatedAt
		}
		return backups[i].Name > backups[j].Name
	})
	return backups, nil
}

// RestoreUserMemoryBackup restores a named backup into USER.md atomically
// under lock. If expectedVersion is non-empty, it enforces optimistic locking.
func RestoreUserMemoryBackup(lanaHome, backupName, expectedVersion string) (string, error) {
	if !backupNameRE.MatchString(backupName) {
		return "", ErrInvalidBackupName
	}
	backupPath := filepath.Join(BackupsDir(lanaHome), backupName)
	backupData, err := os.ReadFile(backupPath)
	if err != nil {
		return "", err
	}
	userPath := SharedUser(lanaHome)
	unlock, err := LockEntries(userPath)
	if err != nil {
		return "", err
	}
	defer unlock()

	current, err := os.ReadFile(userPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if expectedVersion != "" && FileVersion(current) != expectedVersion {
		return "", ErrStaleVersion
	}
	if err := writeBytes(userPath, backupData); err != nil {
		return "", err
	}
	return FileVersion(backupData), nil
}

// cleanupWriteHook allows tests to inject destination write failures to verify
// that source USER.md entries are never removed when a destination write fails.
var cleanupWriteHook func(path string, data []byte) error

// ApplyUserMemoryCleanup executes a confirmed, user-reviewed global memory
// cleanup:
//   - Requires explicit confirm=true and matching expectedVersion.
//   - Locks USER.md and all destination MEMORY.md files in sorted path order.
//   - Creates a recoverable backup before modifying any file.
//   - Writes all destination agent memories FIRST and rolls them back if any
//     write fails, guaranteeing source USER.md is never truncated on error.
//   - Writes cleaned USER.md only after all destination writes succeed.
func ApplyUserMemoryCleanup(lanaHome string, validAgents []string, expectedVersion string, confirm bool, decisions []ReviewDecision) (CleanupResult, error) {
	if !confirm {
		return CleanupResult{}, ErrConfirmationMissing
	}

	userPath := SharedUser(lanaHome)
	validSet := make(map[string]bool, len(validAgents))
	for _, name := range validAgents {
		validSet[name] = true
	}

	// Collect all destination agents mentioned in decisions so we can acquire
	// locks in deterministic sorted order and prevent deadlocks.
	lockPaths := []string{userPath}
	seenPaths := map[string]bool{userPath: true}
	for _, dec := range decisions {
		if dec.Action != ActionMove {
			continue
		}
		target := strings.TrimSpace(dec.TargetAgent)
		if target == "" {
			return CleanupResult{}, ErrTargetAgentRequired
		}
		if !ValidName(target) || !validSet[target] {
			return CleanupResult{}, fmt.Errorf("%w: %s", ErrUnknownAgent, target)
		}
		memPath := Paths(lanaHome, target).Memory
		if !seenPaths[memPath] {
			seenPaths[memPath] = true
			lockPaths = append(lockPaths, memPath)
		}
	}
	sort.Strings(lockPaths)

	unlocks := make([]func(), 0, len(lockPaths))
	defer func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}()
	for _, p := range lockPaths {
		unlock, err := LockEntries(p)
		if err != nil {
			return CleanupResult{}, err
		}
		unlocks = append(unlocks, unlock)
	}

	currentUser, err := os.ReadFile(userPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return CleanupResult{}, err
	}
	if expectedVersion != "" && FileVersion(currentUser) != expectedVersion {
		return CleanupResult{}, ErrStaleVersion
	}

	preview := PreviewUserMemoryCleanupContent(currentUser, validAgents, decisions)
	if len(preview.Errors) > 0 {
		return CleanupResult{}, errors.New(strings.Join(preview.Errors, "; "))
	}

	// Nothing to move or remove and content already identical.
	totalMoved := 0
	for _, list := range preview.Moved {
		totalMoved += len(list)
	}
	if totalMoved == 0 && preview.Removed == 0 && strings.TrimRight(string(currentUser), "\r\n") == preview.AboutYouAfter && !HasLegacySeparator(string(currentUser)) {
		return CleanupResult{
			Version:          FileVersion(currentUser),
			Kept:             preview.Kept,
			Moved:            0,
			Removed:          0,
			CharactersBefore: preview.CharactersBefore,
			CharactersAfter:  preview.CharactersBefore,
		}, nil
	}

	// Create recoverable backup before mutating any file.
	backupName, err := BackupUserMemory(lanaHome, currentUser)
	if err != nil {
		return CleanupResult{}, fmt.Errorf("create backup: %w", err)
	}

	// Write destination agent memories FIRST, tracking prior contents for rollback.
	type fileSnapshot struct {
		path    string
		existed bool
		data    []byte
	}
	var written []fileSnapshot
	rollback := func() {
		for i := len(written) - 1; i >= 0; i-- {
			snap := written[i]
			if !snap.existed {
				_ = os.Remove(snap.path)
			} else {
				_ = writeBytes(snap.path, snap.data)
			}
		}
	}

	targetAgents := make([]string, 0, len(preview.Moved))
	for agentName := range preview.Moved {
		targetAgents = append(targetAgents, agentName)
	}
	sort.Strings(targetAgents)

	for _, agentName := range targetAgents {
		additions := preview.Moved[agentName]
		if len(additions) == 0 {
			continue
		}
		memPath := Paths(lanaHome, agentName).Memory
		priorData, readErr := os.ReadFile(memPath)
		existed := true
		if errors.Is(readErr, os.ErrNotExist) {
			existed = false
			priorData = nil
		} else if readErr != nil {
			rollback()
			return CleanupResult{}, fmt.Errorf("read %s memory: %w", agentName, readErr)
		}

		entries := Parse(string(priorData))
		next := append([]string(nil), entries...)
		for _, item := range additions {
			var applyErr error
			next, applyErr = Apply(next, "add", item, "", MemoryLimit)
			if applyErr != nil {
				rollback()
				return CleanupResult{}, fmt.Errorf("move to %s: %w", agentName, applyErr)
			}
		}
		joined := Join(next)
		if joined != "" && !strings.HasSuffix(joined, "\n") {
			joined += "\n"
		}
		if err := writeCleanupBytes(memPath, []byte(joined)); err != nil {
			rollback()
			return CleanupResult{}, fmt.Errorf("write %s memory: %w", agentName, err)
		}
		written = append(written, fileSnapshot{path: memPath, existed: existed, data: priorData})
	}

	// All destination writes succeeded; now update USER.md atomically.
	afterText := preview.AboutYouAfter
	if afterText != "" && !strings.HasSuffix(afterText, "\n") {
		afterText += "\n"
	}
	afterBytes := []byte(afterText)
	if err := writeCleanupBytes(userPath, afterBytes); err != nil {
		rollback()
		return CleanupResult{}, fmt.Errorf("write USER.md: %w", err)
	}

	return CleanupResult{
		Version:          FileVersion(afterBytes),
		BackupName:       backupName,
		Kept:             preview.Kept,
		Moved:            totalMoved,
		Removed:          preview.Removed,
		CharactersBefore: preview.CharactersBefore,
		CharactersAfter:  utf8.RuneCountInString(preview.AboutYouAfter),
	}, nil
}

func writeCleanupBytes(path string, data []byte) error {
	if cleanupWriteHook != nil {
		return cleanupWriteHook(path, data)
	}
	return writeBytes(path, data)
}

// PromoteResult describes the result of explicitly promoting one agent memory
// entry into shared USER.md.
type PromoteResult struct {
	AboutVersion   string
	AboutContent   string
	AboutChars     int
	AgentVersion   string
	AgentEntries   []string
	AgentChars     int
	AlreadyInAbout bool
}

// PromoteAgentMemoryToUser explicitly copies (and optionally moves) one entry
// from an agent's MEMORY.md into shared USER.md on behalf of the user.
// Destination USER.md is written FIRST so the source entry is never lost if
// writing USER.md fails (for example, over limit or I/O failure).
func PromoteAgentMemoryToUser(lanaHome, agentName string, entryID int, expectedAgentVersion, expectedUserVersion string, removeFromAgent bool) (PromoteResult, error) {
	if !ValidName(agentName) {
		return PromoteResult{}, fmt.Errorf("%w: %s", ErrUnknownAgent, agentName)
	}
	if entryID < 1 {
		return PromoteResult{}, &ApplyError{Kind: ErrInvalid, Field: "entry_id must be at least 1"}
	}

	userPath := SharedUser(lanaHome)
	memPath := Paths(lanaHome, agentName).Memory
	lockPaths := []string{userPath, memPath}
	sort.Strings(lockPaths)
	unlocks := make([]func(), 0, len(lockPaths))
	defer func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}()
	for _, p := range lockPaths {
		unlock, err := LockEntries(p)
		if err != nil {
			return PromoteResult{}, err
		}
		unlocks = append(unlocks, unlock)
	}

	userData, err := os.ReadFile(userPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return PromoteResult{}, err
	}
	if expectedUserVersion != "" && FileVersion(userData) != expectedUserVersion {
		return PromoteResult{}, ErrStaleVersion
	}

	memData, err := os.ReadFile(memPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return PromoteResult{}, err
	}
	if expectedAgentVersion != "" && FileVersion(memData) != expectedAgentVersion {
		return PromoteResult{}, ErrStaleVersion
	}

	entries := Parse(string(memData))
	if entryID > len(entries) {
		return PromoteResult{}, &ApplyError{Kind: ErrNoMatch}
	}
	entry := entries[entryID-1]
	if secretlike.Match(entry) {
		return PromoteResult{}, ErrSecretInMemory
	}

	rawUser := string(userData)
	alreadyInAbout := HasDuplicateInMarkdown(rawUser, entry)
	nextUserBytes := userData
	nextUserDisplay := FormatUserMarkdownForEditor(rawUser)

	if !alreadyInAbout {
		var nextUser string
		if HasLegacySeparator(rawUser) {
			nextUser = AppendMarkdownEntry(FormatUserMarkdownForEditor(rawUser), entry)
		} else {
			nextUser = AppendMarkdownEntry(rawUser, entry)
		}
		newSize := utf8.RuneCountInString(nextUser)
		oldSize := utf8.RuneCountInString(strings.TrimRight(rawUser, "\r\n"))
		if newSize > UserLimit && newSize > oldSize {
			return PromoteResult{}, &ApplyError{Kind: ErrOverLimit, Size: newSize, Limit: UserLimit}
		}
		toWrite := nextUser
		if toWrite != "" && !strings.HasSuffix(toWrite, "\n") {
			toWrite += "\n"
		}
		nextUserBytes = []byte(toWrite)
		if err := writeCleanupBytes(userPath, nextUserBytes); err != nil {
			return PromoteResult{}, err
		}
		nextUserDisplay = nextUser
	}

	nextEntries := entries
	nextMemBytes := memData
	if removeFromAgent {
		nextEntries = append(append([]string(nil), entries[:entryID-1]...), entries[entryID:]...)
		joined := Join(nextEntries)
		if joined != "" && !strings.HasSuffix(joined, "\n") {
			joined += "\n"
		}
		nextMemBytes = []byte(joined)
		if err := writeCleanupBytes(memPath, nextMemBytes); err != nil {
			return PromoteResult{}, err
		}
	}

	return PromoteResult{
		AboutVersion:   FileVersion(nextUserBytes),
		AboutContent:   nextUserDisplay,
		AboutChars:     utf8.RuneCountInString(nextUserDisplay),
		AgentVersion:   FileVersion(nextMemBytes),
		AgentEntries:   nextEntries,
		AgentChars:     Size(nextEntries),
		AlreadyInAbout: alreadyInAbout,
	}, nil
}
