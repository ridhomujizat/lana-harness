package orchestration

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// profileFrontmatter is the synchronized YAML frontmatter of a Markdown profile (REQ-OR-09).
type profileFrontmatter struct {
	ID               string          `yaml:"id"`
	Name             string          `yaml:"name"`
	Kind             string          `yaml:"kind,omitempty"`
	Executor         string          `yaml:"executor"`
	AgentName        string          `yaml:"agent_name,omitempty"`
	ProviderID       string          `yaml:"provider_id,omitempty"`
	ModelID          string          `yaml:"model_id,omitempty"`
	Account          *AccountBinding `yaml:"account,omitempty"`
	AllowedDevices   []string        `yaml:"allowed_devices,omitempty"`
	Skills           []string        `yaml:"skills,omitempty"`
	ScopePaths       []string        `yaml:"scope_paths,omitempty"`
	Permissions      []string        `yaml:"permissions,omitempty"`
	AcceptanceChecks []string        `yaml:"acceptance_checks,omitempty"`
	RetryLimit       int             `yaml:"retry_limit,omitempty"`
}

// ExportProfileMarkdown renders a Profile as synchronized Markdown with YAML
// frontmatter (REQ-OR-09, AC-OR-16). Local account refs are omitted when
// sanitize is true.
func ExportProfileMarkdown(p Profile, sanitize bool) (string, error) {
	fm := profileFrontmatter{
		ID:               p.ID,
		Name:             p.Name,
		Kind:             p.Kind,
		Executor:         p.Executor,
		AgentName:        p.AgentName,
		ProviderID:       p.ProviderID,
		ModelID:          p.ModelID,
		AllowedDevices:   p.AllowedDevices,
		Skills:           p.Skills,
		ScopePaths:       p.ScopePaths,
		Permissions:      p.Permissions,
		AcceptanceChecks: p.AcceptanceChecks,
		RetryLimit:       p.RetryLimit,
	}
	if p.Account != nil && !sanitize {
		acct := *p.Account
		fm.Account = &acct
	}
	if sanitize {
		fm.AllowedDevices = nil
		fm.ScopePaths = nil
	}
	raw, err := yaml.Marshal(fm)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("---\n")
	b.Write(raw)
	b.WriteString("---\n")
	if strings.TrimSpace(p.Instructions) != "" {
		b.WriteString("\n")
		b.WriteString(strings.TrimSpace(p.Instructions))
		b.WriteString("\n")
	}
	return b.String(), nil
}

// ImportProfileMarkdown parses a Markdown profile through the same validation
// model as UI and chat (REQ-OR-09, AC-OR-16).
func ImportProfileMarkdown(md string) (Profile, error) {
	trimmed := strings.TrimSpace(md)
	if !strings.HasPrefix(trimmed, "---") {
		return Profile{}, codedErr(ErrInvalidInput, "invalid_markdown_profile", "markdown profile must start with YAML frontmatter (---)", nil)
	}
	rest := strings.TrimPrefix(trimmed, "---")
	rest = strings.TrimPrefix(rest, "\r\n")
	rest = strings.TrimPrefix(rest, "\n")
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return Profile{}, codedErr(ErrInvalidInput, "invalid_markdown_profile", "unterminated YAML frontmatter", nil)
	}
	fmRaw := rest[:idx]
	body := strings.TrimSpace(rest[idx+4:])

	var fm profileFrontmatter
	if err := yaml.Unmarshal([]byte(fmRaw), &fm); err != nil {
		return Profile{}, codedErr(ErrInvalidInput, "invalid_markdown_profile", fmt.Sprintf("invalid YAML frontmatter: %v", err), nil)
	}
	if strings.TrimSpace(fm.Executor) == "" {
		return Profile{}, codedErr(ErrInvalidInput, "invalid_markdown_profile", "minimal profile must name an executor", nil)
	}
	if fm.ID == "" {
		fm.ID = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(fm.Executor), " ", "-"))
	}
	if fm.Name == "" {
		fm.Name = fm.ID
	}
	if fm.Kind == "" {
		if fm.Executor == "lana" || fm.AgentName != "" {
			fm.Kind = "native_agent"
		} else {
			fm.Kind = "tool"
		}
	}
	return Profile{
		ID:               fm.ID,
		Name:             fm.Name,
		Kind:             fm.Kind,
		Executor:         fm.Executor,
		AgentName:        fm.AgentName,
		ProviderID:       fm.ProviderID,
		ModelID:          fm.ModelID,
		Account:          fm.Account,
		AllowedDevices:   fm.AllowedDevices,
		Instructions:     body,
		Skills:           fm.Skills,
		ScopePaths:       fm.ScopePaths,
		Permissions:      fm.Permissions,
		AcceptanceChecks: fm.AcceptanceChecks,
		RetryLimit:       fm.RetryLimit,
		Provenance:       "markdown",
	}, nil
}

// BoardTemplate is the sanitized export/import format for reusable boards
// (REQ-OR-20, REQ-OR-30, AC-OR-17, AC-OR-23). It strictly omits credentials,
// local account bindings, machine paths, private inputs, history and approvals.
type BoardTemplate struct {
	SchemaVersion int             `json:"schema_version"`
	Name          string          `json:"name"`
	Stages        []Stage         `json:"stages"`
	Profiles      []Profile       `json:"profiles,omitempty"`
	Limits        *ResourceLimits `json:"limits,omitempty"`
	RequiredTools []string        `json:"required_tools,omitempty"`
	Sanitized     bool            `json:"sanitized"`
}

// SanitizeBoardForExport builds a clean BoardTemplate stripping all local
// account bindings, machine paths, credentials, private inputs and history.
func SanitizeBoardForExport(board Board, settings ScopeSettings) BoardTemplate {
	stages := make([]Stage, 0, len(board.Stages))
	toolsMap := map[string]bool{}
	for _, st := range board.Stages {
		cleanStage := Stage{
			ID:                   st.ID,
			Name:                 st.Name,
			Kind:                 st.Kind,
			Order:                st.Order,
			ApplicabilityRules:   cloneJSON(st.ApplicabilityRules),
			TransitionConditions: cloneJSON(st.TransitionConditions),
			Gates:                cloneJSON(st.Gates),
			Skills:               cloneJSON(st.Skills),
			Instructions:         RedactSensitive(st.Instructions),
			Tools:                cloneJSON(st.Tools),
		}
		for _, t := range st.Tools {
			toolsMap[t] = true
		}
		if len(st.RolePolicies) > 0 {
			cleanStage.RolePolicies = make(map[string]*RolePolicy, len(st.RolePolicies))
			for role, rp := range st.RolePolicies {
				if rp == nil {
					continue
				}
				cp := &RolePolicy{
					StageID:       rp.StageID,
					Role:          rp.Role,
					Mode:          rp.Mode,
					FixedChoiceID: rp.FixedChoiceID,
					Choices:       make([]StageChoice, 0, len(rp.Choices)),
				}
				for _, ch := range rp.Choices {
					cleanChoice := StageChoice{
						ID:         ch.ID,
						ProfileID:  ch.ProfileID,
						ProviderID: ch.ProviderID,
						ModelID:    ch.ModelID,
						Effort:     ch.Effort,
						UseFor:     RedactSensitive(ch.UseFor),
						// Strip local account bindings & device IDs (REQ-OR-20, REQ-OR-30, AC-OR-23)!
						Account:  nil,
						DeviceID: "",
					}
					toolsMap[ch.ProfileID] = true
					cp.Choices = append(cp.Choices, cleanChoice)
				}
				cleanStage.RolePolicies[role] = cp
			}
		}
		stages = append(stages, cleanStage)
	}

	profiles := make([]Profile, 0, len(settings.Profiles))
	for _, p := range settings.Profiles {
		cleanP := Profile{
			ID:               p.ID,
			Name:             p.Name,
			Kind:             p.Kind,
			Executor:         p.Executor,
			AgentName:        p.AgentName,
			ProviderID:       p.ProviderID,
			ModelID:          p.ModelID,
			Instructions:     RedactSensitive(p.Instructions),
			Skills:           cloneJSON(p.Skills),
			AcceptanceChecks: cloneJSON(p.AcceptanceChecks),
			RetryLimit:       p.RetryLimit,
			Provenance:       "template",
			// Strip local account bindings, machine paths, allowed devices & permissions.
			Account:        nil,
			AllowedDevices: nil,
			ScopePaths:     stripAbsPaths(p.ScopePaths),
		}
		toolsMap[p.Executor] = true
		profiles = append(profiles, cleanP)
	}

	reqTools := make([]string, 0, len(toolsMap))
	for t := range toolsMap {
		if strings.TrimSpace(t) != "" {
			reqTools = append(reqTools, t)
		}
	}
	lim := settings.Limits
	return BoardTemplate{
		SchemaVersion: 1,
		Name:          board.Name,
		Stages:        stages,
		Profiles:      profiles,
		Limits:        &lim,
		RequiredTools: reqTools,
		Sanitized:     true,
	}
}

func stripAbsPaths(paths []string) []string {
	var out []string
	for _, p := range paths {
		if filepath.IsAbs(p) || strings.HasPrefix(p, "~") || strings.Contains(p, "/Users/") || strings.Contains(p, "/home/") {
			continue
		}
		out = append(out, p)
	}
	return out
}

// ValidateImportedTemplate checks a BoardTemplate against available tools and
// returns any unresolved tools/permissions that must be resolved before
// activating the imported board (REQ-OR-20, AC-OR-17).
func ValidateImportedTemplate(tpl BoardTemplate, availableCatalog []ChoiceCatalogItem) (unresolvedTools []string, err error) {
	if strings.TrimSpace(tpl.Name) == "" {
		return nil, codedErr(ErrInvalidInput, "invalid_template", "template name is required", nil)
	}
	if len(tpl.Stages) == 0 {
		return nil, codedErr(ErrInvalidInput, "invalid_template", "template must include at least one stage", nil)
	}
	avail := map[string]bool{}
	for _, item := range availableCatalog {
		if item.Available {
			avail[item.ID] = true
			avail[item.ProfileID] = true
			avail[item.Executor] = true
		}
	}
	seen := map[string]bool{}
	for _, tool := range tpl.RequiredTools {
		if tool != "" && !avail[tool] && !seen[tool] {
			seen[tool] = true
			unresolvedTools = append(unresolvedTools, tool)
		}
	}
	for _, st := range tpl.Stages {
		for _, rp := range st.RolePolicies {
			if rp == nil {
				continue
			}
			for _, ch := range rp.Choices {
				if ch.ProfileID != "" && !avail[ch.ProfileID] && !seen[ch.ProfileID] {
					seen[ch.ProfileID] = true
					unresolvedTools = append(unresolvedTools, ch.ProfileID)
				}
			}
		}
	}
	return unresolvedTools, nil
}

// SettingsPatch is the structured mutation payload for PATCH /orchestration/settings
// and natural-language settings updates (REQ-OR-09, AC-OR-16).
type SettingsPatch struct {
	EvidenceRequests  []EvidenceRequest         `json:"evidence_requests,omitempty"`
	DoneWhen          []DoneWhenItem            `json:"done_when,omitempty"`
	CommandID         string                    `json:"command_id"`
	ExpectedRevision  int                       `json:"expected_revision"`
	Autonomy          *AutonomyMode             `json:"autonomy,omitempty"`
	Questions         *string                   `json:"questions,omitempty"`
	Coordinator       *string                   `json:"coordinator,omitempty"`
	Reviewer          *string                   `json:"reviewer,omitempty"`
	Limits            *ResourceLimits           `json:"limits,omitempty"`
	Git               *GitPolicy                `json:"git,omitempty"`
	Profiles          *[]Profile                `json:"profiles,omitempty"`
	DefaultStages     *[]Stage                  `json:"stages,omitempty"`
	DeviceMappings    *[]DeviceWorkspaceMapping `json:"device_mappings,omitempty"`
	KnowledgeLearning *bool                     `json:"knowledge_learning,omitempty"`
	MarkdownProfile   string                    `json:"markdown_profile,omitempty"`
	ChatInstruction   string                    `json:"chat_instruction,omitempty"`
	Source            string                    `json:"source,omitempty"` // "ui" | "chat" | "markdown"
	CallerPermissions []string                  `json:"caller_permissions,omitempty"`
}

var workersNumRE = regexp.MustCompile(`(?i)\b(?:set\s+)?(\d+)\s+workers?\b`)
var reviewerRE = regexp.MustCompile(`(?i)\b(?:change|set)\s+(?:the\s+)?reviewer\s+(?:to\s+)?([a-z0-9_-]+)`)
var coordinatorRE = regexp.MustCompile(`(?i)\b(?:change|set)\s+(?:the\s+)?(?:coordinator|lead)\s+(?:to\s+)?([a-z0-9_-]+)`)

// ApplyNaturalLanguageSettings translates an owner's ordinary-language settings
// request into a validated SettingsPatch (REQ-OR-09, AC-OR-16).
func ApplyNaturalLanguageSettings(instruction string, current ScopeSettings) (SettingsPatch, []string) {
	lower := strings.ToLower(strings.TrimSpace(instruction))
	patch := SettingsPatch{Source: "chat"}
	var changes []string

	if m := workersNumRE.FindStringSubmatch(instruction); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			lim := current.Limits
			lim.MaxScopeConcurrent = n
			patch.Limits = &lim
			changes = append(changes, fmt.Sprintf("max_scope_concurrent=%d", n))
		}
	} else if strings.Contains(lower, "two workers") {
		lim := current.Limits
		lim.MaxScopeConcurrent = 2
		patch.Limits = &lim
		changes = append(changes, "max_scope_concurrent=2")
	} else if strings.Contains(lower, "three workers") {
		lim := current.Limits
		lim.MaxScopeConcurrent = 3
		patch.Limits = &lim
		changes = append(changes, "max_scope_concurrent=3")
	}

	if m := reviewerRE.FindStringSubmatch(instruction); len(m) == 2 {
		rev := strings.TrimSpace(m[1])
		patch.Reviewer = &rev
		changes = append(changes, "reviewer="+rev)
	}
	if m := coordinatorRE.FindStringSubmatch(instruction); len(m) == 2 {
		coord := strings.TrimSpace(m[1])
		patch.Coordinator = &coord
		changes = append(changes, "coordinator="+coord)
	}

	if strings.Contains(lower, "direct commit") || strings.Contains(lower, "without mr") || strings.Contains(lower, "no mr") || strings.Contains(lower, "without pr") {
		git := current.Git
		git.AutoCommit = true
		git.CreatePR = false
		patch.Git = &git
		changes = append(changes, "git.auto_commit=true,git.create_pr=false")
	}
	if strings.Contains(lower, "ask first") {
		mode := AutonomyAskFirst
		patch.Autonomy = &mode
		changes = append(changes, "autonomy=ask_first")
	} else if strings.Contains(lower, "full auto") {
		mode := AutonomyFullAuto
		patch.Autonomy = &mode
		changes = append(changes, "autonomy=full_auto")
	} else if strings.Contains(lower, "auto mode") || strings.Contains(lower, "set autonomy to auto") {
		mode := AutonomyAuto
		patch.Autonomy = &mode
		changes = append(changes, "autonomy=auto")
	}
	return patch, changes
}

// IntentDecision classifies whether an owner utterance explicitly requests
// managed Lana task orchestration (REQ-OR-31, AC-OR-24, AC-OR-26).
type IntentDecision struct {
	Activate            bool   `json:"activate"`
	Action              string `json:"action"` // "start" | "followup" | "cancel" | "none"
	ClarificationNeeded string `json:"clarification_needed,omitempty"`
	Reason              string `json:"reason"`
}

// ClassifyActivationIntent strictly distinguishes explicit owner requests for
// Lana tasks ("Pakai task Lana untuk ini", "Use Lana task for this", etc.)
// from quotations, negations, documentation, tool output, questions about the
// feature, or unrelated chat (REQ-OR-31, AC-OR-26).
func ClassifyActivationIntent(ownerMessage, goal string, hasActiveTask bool) IntentDecision {
	raw := strings.TrimSpace(ownerMessage)
	if raw == "" {
		return IntentDecision{Activate: false, Action: "none", Reason: "empty owner message"}
	}
	// "/lana-task …" is the owner's own command in the Workbench: nothing to
	// guess, whatever words follow it.
	command, rest := cutTaskCommand(raw)
	if command {
		// Only the bare word cancels: "cancel button in the form" is work.
		switch strings.ToLower(rest) {
		case "batalkan", "batalkan task", "cancel", "cancel task", "cancel this task":
			if hasActiveTask {
				return IntentDecision{Activate: true, Action: "cancel", Reason: "explicit cancel request"}
			}
		}
		if wantsTalkFirst(rest) {
			return talkFirstIntent
		}
		return startIntent(goal)
	}
	lower := strings.ToLower(raw)

	// Reject quoted examples, markdown/code blocks, tool outputs, documentation snippets.
	if strings.HasPrefix(raw, ">") ||
		strings.HasPrefix(raw, "```") ||
		strings.HasPrefix(lower, "tool output:") ||
		strings.HasPrefix(lower, "doc:") ||
		strings.HasPrefix(lower, "example:") ||
		(strings.HasPrefix(raw, `"`) && strings.HasSuffix(raw, `"`)) ||
		(strings.HasPrefix(raw, `'`) && strings.HasSuffix(raw, `'`)) ||
		(strings.HasPrefix(raw, `“`) && strings.HasSuffix(raw, `”`)) {
		return IntentDecision{Activate: false, Action: "none", Reason: "quoted text, documentation or tool output"}
	}

	// Reject negations ("don't use lana task", "jangan pakai task lana", "no lana task").
	negations := []string{
		"don't use lana", "do not use lana", "dont use lana",
		"not a lana task", "without lana task", "no lana task",
		"jangan pakai task lana", "jangan gunakan task lana", "bukan task lana",
		"tanpa task lana", "tidak usah pakai task lana",
	}
	for _, neg := range negations {
		if strings.Contains(lower, neg) {
			return IntentDecision{Activate: false, Action: "none", Reason: "explicit negation"}
		}
	}

	// Reject questions about the feature ("what is lana task?", "how does lana task work?", "apa itu task lana?").
	questionPrefixes := []string{
		"what is ", "how does ", "how do ", "can you explain ", "explain ",
		"apa itu ", "bagaimana cara kerja ", "jelaskan ",
	}
	for _, qp := range questionPrefixes {
		if strings.HasPrefix(lower, qp) && (strings.Contains(lower, "lana task") || strings.Contains(lower, "task lana")) {
			return IntentDecision{Activate: false, Action: "none", Reason: "question about the feature"}
		}
	}

	// Check explicit cancellation of active task in chat.
	if hasActiveTask {
		if strings.Contains(lower, "batalkan task") || strings.Contains(lower, "cancel this task") || strings.Contains(lower, "cancel task") {
			return IntentDecision{Activate: true, Action: "cancel", Reason: "explicit cancel request"}
		}
	}

	// Check explicit invocation phrases in English or Indonesian.
	explicitTriggers := []string{
		"pakai task lana", "gunakan task lana", "buat task lana", "jalankan dengan task lana",
		"use lana task", "use a lana task", "start a lana task", "run as a lana task",
		"make this a lana task", "track this with lana", "lana task for", "lana task untuk",
		"mulai task lana", "jalankan task lana", "mulai lana task", "pakai lana task",
		"gunakan lana task", "buat lana task", "jalankan lana task",
		"start lana task", "create a lana task", "create lana task",
	}
	matched := false
	for _, trig := range explicitTriggers {
		if strings.Contains(lower, trig) {
			// Ensure trigger is not merely quoted inside a sentence like: The docs say "use lana task".
			if isInsideQuotes(lower, trig) {
				return IntentDecision{Activate: false, Action: "none", Reason: "trigger phrase appears inside quotes"}
			}
			if refusedBefore(lower, trig) {
				return IntentDecision{Activate: false, Action: "none", Reason: "explicit negation"}
			}
			matched = true
			break
		}
	}

	if !matched {
		// Follow-up modification on an existing active task (e.g. "tambahkan tes untuk koma").
		if hasActiveTask && (strings.Contains(lower, "tambahkan") || strings.Contains(lower, "add test") || strings.Contains(lower, "add a test") || strings.Contains(lower, "update the task") || strings.Contains(lower, "ubah task")) {
			return IntentDecision{Activate: true, Action: "followup", Reason: "follow-up on active task"}
		}
		return IntentDecision{Activate: false, Action: "none", Reason: noExplicitRequest}
	}

	if wantsTalkFirst(raw) {
		return talkFirstIntent
	}
	return startIntent(goal)
}

// talkFirstIntent answers an owner who names a task but wants to talk about it
// first. Nothing starts until the owner says so.
var talkFirstIntent = IntentDecision{
	Action:              "none",
	ClarificationNeeded: "The owner wants to discuss this first. Talk it through in chat, and start the task when the owner says so.",
	Reason:              "the owner wants to discuss first",
}

// wantsTalkFirst reports an owner who wants to discuss before anything starts.
func wantsTalkFirst(text string) bool {
	return asksFor(text, "discuss first", "discuss it first", "discuss this first", "talk about it first", "talk it through first", "don't start yet", "do not start yet",
		"diskusi dulu", "diskusikan dulu", "bahas dulu", "ngobrol dulu", "jangan mulai dulu", "jangan dikerjakan dulu")
}

// wantsPlanFirst reports an owner who wants to see the plan before any work.
func wantsPlanFirst(text string) bool {
	return asksFor(text, "plan first", "plan it first", "plan this first", "make a plan first", "show me the plan first", "plan before",
		"rencanakan dulu", "buat rencana dulu", "bikin rencana dulu", "susun rencana dulu", "rencananya dulu")
}

func asksFor(text string, phrases ...string) bool {
	lower := strings.ToLower(text)
	return slices.ContainsFunc(phrases, func(p string) bool {
		return strings.Contains(lower, p) && !refusedBefore(lower, p) && !strings.Contains(lower, "no need to "+p) && !isInsideQuotes(lower, p)
	})
}

// consentWords are all the words of a plain yes to a suggested task.
var consentWords = strings.Fields("ya iya yes yep ok oke okay sure boleh silakan silahkan setuju lanjut lanjutkan mulai start saja aja please go ahead do it gas deh dong yuk")

func isConsent(text string) bool {
	words := strings.Fields(plainWords(text))
	return len(words) > 0 && len(words) <= 5 && !slices.ContainsFunc(words, func(w string) bool { return !slices.Contains(consentWords, w) })
}

// canSuggest tells whether the message was ordinary talk about work, for which
// an agent may suggest a task.
func (d IntentDecision) canSuggest() bool {
	return d.Reason == noExplicitRequest || d.Reason == talkFirstIntent.Reason
}

const noExplicitRequest = "no explicit request for managed Lana orchestration"

// startIntent starts a task, or asks what it is about when the goal is only
// "ini"/"this".
func startIntent(goal string) IntentDecision {
	resolvedGoal := strings.TrimSpace(goal)
	if resolvedGoal == "" || strings.EqualFold(resolvedGoal, "ini") || strings.EqualFold(resolvedGoal, "this") || strings.EqualFold(resolvedGoal, "it") {
		return IntentDecision{
			Activate:            false,
			Action:              "none",
			ClarificationNeeded: "What specific work or goal should this Lana task track?",
			Reason:              "ambiguous reference without a resolved goal",
		}
	}
	return IntentDecision{Activate: true, Action: "start", Reason: "explicit owner request"}
}

// taskCommand is the slash command that starts a Lana task in the Workbench.
const taskCommand = "/lana-task"

// cutTaskCommand reports whether the message is the /lana-task command, and
// returns the text after it.
func cutTaskCommand(message string) (bool, string) {
	if len(message) < len(taskCommand) || !strings.EqualFold(message[:len(taskCommand)], taskCommand) {
		return false, ""
	}
	rest := message[len(taskCommand):]
	if rest != "" && !strings.ContainsAny(rest[:1], " \t\r\n") {
		return false, ""
	}
	return true, strings.TrimSpace(rest)
}

// refusedBefore reports whether the words right before the trigger turn it
// into a refusal ("jangan mulai task lana") or a how-to question.
func refusedBefore(s, trigger string) bool {
	before := strings.TrimSpace(s[:strings.Index(s, trigger)])
	for _, word := range []string{
		"jangan", "jangan dulu", "tidak usah", "gak usah", "ga usah", "nggak usah", "tidak perlu", "belum",
		"don't", "dont", "do not", "never", "cara", "how to", "how do i",
	} {
		if before == word || strings.HasSuffix(before, " "+word) {
			return true
		}
	}
	return false
}

func isInsideQuotes(s, substr string) bool {
	idx := strings.Index(s, substr)
	if idx < 0 {
		return false
	}
	prefix := s[:idx]
	doubleQuotes := strings.Count(prefix, `"`)
	curlyOpen := strings.Count(prefix, `“`)
	curlyClose := strings.Count(prefix, `”`)
	backticks := strings.Count(prefix, "`")
	return doubleQuotes%2 == 1 || curlyOpen > curlyClose || backticks%2 == 1
}
