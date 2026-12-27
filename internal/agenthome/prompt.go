package agenthome

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// DiscussionPrompt is what a team lead's prompt says about room discussions
// (spec 47 REQ-RDS-017, REQ-RDS-041).
type DiscussionPrompt struct {
	Team    string
	Purpose string
	// Mode is "auto" (the lead decides) or "ask" (only when the owner asks).
	Mode   string
	Rounds int
	// Extra is "once", "ask" or "never".
	Extra string
	// Memory is the room memory lines, or "".
	Memory string
}

// RosterEntry is one teammate in the team roster section of a prompt.
type RosterEntry struct {
	Name        string
	Description string
	// Knows summarizes the member's knowledge domain ("48 pages · a, b, c"),
	// "" when it has none (knowledge-aware discussions).
	Knows string
	// Can lists what the member can do ("Claude Code, files, shell").
	Can []string
}

// ToolNote is the prompt guidance of one offered tool (REQ-ECX-010).
type ToolNote struct {
	Name string
	Text string
}

// PromptInput is the data for one system prompt.
type PromptInput struct {
	Persona   string
	Job       string
	User      []string
	Memory    []string
	ToolNotes []ToolNote
	// HasMCP reports whether the agent has at least one MCP server configured
	// (REQ-ECX-012).
	HasMCP bool
	// DeferredTools are the deferrable MCP tool names of the turn
	// (REQ-DTL-003). Empty adds no section and does not change on load.
	DeferredTools []string
	Skills        []Skill
	// Project is the rendered project section: the heading lines and the
	// <project-context> blocks of the workspace's context files (REQ-PCX-002).
	// Empty when the agent has no context files.
	Project string
	Roster  []RosterEntry
	// Discussion is set for a team lead's turn (spec 47 REQ-RDS-017).
	Discussion     *DiscussionPrompt
	Agent          string
	Channel        string
	Workspace      string
	UnavailableMCP map[string]string
	// RelevantMemory holds the formatted "m<n>: <entry>" lines of the entries
	// picked for this turn's first user message (REQ-ECX-024).
	RelevantMemory []string
	// RelevantKnowledge holds the formatted "<title> (<path>): <text>" lines
	// of the knowledge pages picked for this turn's first user message
	// (REQ-KNW-050).
	RelevantKnowledge []string
	SharedMemory      string
	ProjectRecent     string // the project's other chats and tasks
	RelevantSkills    []string
	// Jobs is the background-jobs context line, empty when the session has no
	// jobs (REQ-JOB-017).
	Jobs string
	Now  time.Time
}

// blockerGeneralRules is always in the head prompt: how to report a request
// that cannot be finished, and when tool status belongs in an answer
// (REQ-ECX-001, REQ-ECX-012).
const blockerGeneralRules = "# When something blocks you\n" +
	"- When you cannot finish the request, say so plainly and say what is still needed, so the owner can decide the next step.\n" +
	"- End each turn by telling the owner the result, including partial results, because the owner may not see the tool calls.\n" +
	"- Talk about tools, MCP servers, or their status only when the current request needs them or the owner asks; unrelated status reports are noise."

const chartRules = "# Charts and diagrams\n" +
	"- To draw a diagram in the web chat (a flow, sequence, states, or architecture), use a fenced ```mermaid code block. Keep labels short; quote labels that hold punctuation.\n" +
	"- To render a chart in the web chat, use a fenced ```chart block containing valid JSON.\n" +
	"- Supported types: area, line, bar (optional stacked:true, points:true), hbar, donut, pie, gauge, scatter, radar, heatmap, funnel.\n" +
	"- Fields: area/line/bar/hbar/radar take {type,title,unit,labels,series:[{name,values,color}]}; donut/pie/funnel take {type,title,unit,items:[{label,value,color}]}; gauge takes {type,title,unit,value,min,max,target,label}; scatter takes {type,title,x_label,y_label,series:[{name,points:[{x,y,r,label}]}]}; heatmap takes {type,title,rows,cols,values:[[...]]}.\n" +
	"- Keep charts compact: at most 400 total data points, 12 series, and 48 KB JSON. CLI and Telegram show the raw JSON block as a fallback."

// blockerMCPRules is added to the blocker section only when the agent has an
// MCP server (REQ-ECX-012).
const blockerMCPRules = "- When an MCP server you need is unavailable or a call to it fails, say so in your answer: name it, quote the error, say what you could not do, and say what the owner can do (for example: check the server in Settings → MCP, add a secret, or retry).\n" +
	"- Do not work around a missing or failing MCP server by calling it or its API by hand (for example with bash), because that bypasses the server's own setup and status."

// Section is one named part of a system prompt. Name is the stable identity
// used to diff two prompts; Text is the rendered section, heading included.
type Section struct {
	Name string
	Text string
}

// The section names.
const (
	SectionPersona       = "persona"
	SectionJob           = "job"
	SectionTeam          = "team"
	SectionUser          = "user"
	SectionMemory        = "memory"
	SectionSkills        = "skills"
	SectionProject       = "project"
	SectionToolNotes     = "tool_notes"
	SectionDeferredTools = "deferred_tools"
	SectionBlockers      = "blockers"
	SectionCharts        = "charts"
	SectionRuntime       = "runtime"
)

// BuildSections renders the named system prompt sections in cache-friendly
// order: shared core instructions and stable tool guidance first (reusable
// across agents with the same toolset), followed by agent-specific persona,
// job, team, user preferences, memory, skills, project context, and runtime
// metadata. Empty sections are skipped (REQ-LTC-002).
func BuildSections(in PromptInput) []Section {
	sections := []Section{}
	sections = append(sections, Section{Name: SectionBlockers, Text: blockerRules(in.HasMCP)})
	if in.Channel == "web" {
		sections = append(sections, Section{Name: SectionCharts, Text: chartRules})
	}
	if notes := toolNotes(in.ToolNotes); notes != "" {
		sections = append(sections, Section{Name: SectionToolNotes, Text: notes})
	}
	// REQ-DTL-003: the deferred tools section stays next to tool notes in the
	// stable shared prefix and never changes on load.
	if deferred := deferredToolsSection(in.DeferredTools); deferred != "" {
		sections = append(sections, Section{Name: SectionDeferredTools, Text: deferred})
	}
	if persona := strings.TrimSpace(in.Persona); persona != "" {
		sections = append(sections, Section{Name: SectionPersona, Text: persona})
	}
	if job := strings.TrimSpace(in.Job); job != "" {
		sections = append(sections, Section{Name: SectionJob, Text: "# Your job\n" + job})
	}
	if len(in.Roster) > 0 {
		text := "# Your team\n" + roster(in.Roster)
		if in.Discussion != nil {
			text += "\n\n" + discussionGuide(*in.Discussion)
		}
		sections = append(sections, Section{Name: SectionTeam, Text: text})
	}
	if len(in.User) > 0 {
		sections = append(sections, Section{Name: SectionUser, Text: "# About the user\n" + section(in.User, UserLimit)})
	}
	if len(in.Memory) > 0 {
		text, _ := MemoryView(in.Memory)
		sections = append(sections, Section{Name: SectionMemory, Text: "# Your memory\n" + text})
	}
	if len(in.Skills) > 0 {
		lines := []string{"# Skills"}
		for _, skill := range in.Skills {
			lines = append(lines, "- "+skill.Name+": "+skill.Description)
		}
		sections = append(sections, Section{Name: SectionSkills, Text: strings.Join(lines, "\n")})
	}
	if in.Project != "" {
		sections = append(sections, Section{Name: SectionProject, Text: in.Project})
	}
	sections = append(sections, Section{Name: SectionRuntime, Text: "# Runtime context\n" + runtimeContext(in)})
	return sections
}

// blockerRules renders the general blocker rules and, when the agent has an
// MCP server, the MCP-specific rules (REQ-ECX-012).
func blockerRules(hasMCP bool) string {
	if !hasMCP {
		return blockerGeneralRules
	}
	return blockerGeneralRules + "\n" + blockerMCPRules
}

// toolNotes renders one "## <tool>" block per guidance note, in tool-name
// order. Empty notes are skipped, and "" means no section is rendered
// (REQ-ECX-010).
func toolNotes(notes []ToolNote) string {
	list := make([]ToolNote, 0, len(notes))
	for _, note := range notes {
		name := strings.TrimSpace(note.Name)
		text := strings.TrimSpace(note.Text)
		if name == "" || text == "" {
			continue
		}
		list = append(list, ToolNote{Name: name, Text: text})
	}
	if len(list) == 0 {
		return ""
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	blocks := make([]string, 0, len(list))
	for _, note := range list {
		blocks = append(blocks, "## "+note.Name+"\n"+note.Text)
	}
	return "# Tool notes\n" + strings.Join(blocks, "\n\n")
}

// deferredToolsSection renders the deferred tools section (REQ-DTL-003): a
// short guide, then the deferrable built-in names and MCP names grouped by
// server, with servers and names sorted. It contains no schema and does not
// change on load. "" means no section.
func deferredToolsSection(names []string) string {
	var builtins []string
	byServer := map[string][]string{}
	hasSecretRequest := false
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if server, _, ok := splitMCPToolName(name); ok {
			byServer[server] = append(byServer[server], name)
			continue
		}
		if name == "secret_request" {
			hasSecretRequest = true
		}
		builtins = append(builtins, name)
	}
	if len(builtins) == 0 && len(byServer) == 0 {
		return ""
	}
	sort.Strings(builtins)
	servers := make([]string, 0, len(byServer))
	for server := range byServer {
		servers = append(servers, server)
	}
	sort.Strings(servers)
	lines := []string{
		"# Deferred tools",
		"These tools are deferred: the prompt lists only their names, not their schemas.",
		"Call tool_search once with select:<name1>,<name2> (or keywords) to load only the exact tools you need.",
		"You can also call a deferred tool directly by its name.",
	}
	if hasSecretRequest {
		lines = append(lines, "Never ask the owner to paste API keys, tokens, or passwords in chat; load and use secret_request instead.")
	}
	if len(builtins) > 0 {
		lines = append(lines, "built-in: "+strings.Join(builtins, ", "))
	}
	for _, server := range servers {
		tools := byServer[server]
		sort.Strings(tools)
		lines = append(lines, server+": "+strings.Join(tools, ", "))
	}
	return strings.Join(lines, "\n")
}

// splitMCPToolName splits mcp__<server>__<tool> into its server and tool parts.
// ok is false for any other name.
func splitMCPToolName(name string) (server, tool string, ok bool) {
	rest, found := strings.CutPrefix(name, "mcp__")
	if !found {
		return "", "", false
	}
	i := strings.Index(rest, "__")
	if i <= 0 || i+2 >= len(rest) {
		return "", "", false
	}
	return rest[:i], rest[i+2:], true
}

// Build renders the system prompt. Empty sections are skipped.
func Build(in PromptInput) string {
	sections := BuildSections(in)
	texts := make([]string, 0, len(sections))
	for _, section := range sections {
		texts = append(texts, section.Text)
	}
	return strings.Join(texts, "\n\n")
}

// ContextBlock renders the volatile per-turn context: the date, the relevant
// memory and knowledge, the unavailable MCP servers, and the background jobs
// (REQ-LTC-001, REQ-ECX-024, REQ-KNW-050, REQ-JOB-017). It is added to the
// first user message of a turn so the head prompt stays byte-stable.
func ContextBlock(in PromptInput) string {
	lines := []string{"<context>", "date: " + stamp(in)}
	if len(in.RelevantMemory) > 0 {
		lines = append(lines, "relevant memory:")
		for _, entry := range in.RelevantMemory {
			lines = append(lines, "- "+entry)
		}
	}
	if len(in.RelevantSkills) > 0 {
		lines = append(lines, "Load matching skills with skill_load before web research: "+strings.Join(in.RelevantSkills, ", "))
	}
	if len(in.RelevantKnowledge) > 0 {
		lines = append(lines, "relevant knowledge:")
		for _, entry := range in.RelevantKnowledge {
			lines = append(lines, "- "+entry)
		}
	}
	if in.SharedMemory != "" {
		lines = append(lines, in.SharedMemory)
	}
	if in.ProjectRecent != "" {
		lines = append(lines, in.ProjectRecent)
	}
	if line := unavailableMCPLine(in.UnavailableMCP); line != "" {
		lines = append(lines, line)
	}
	if in.Jobs != "" {
		lines = append(lines, in.Jobs)
	}
	lines = append(lines, "</context>")
	return strings.Join(lines, "\n")
}

// stamp formats now like the old runtime context date line.
func stamp(in PromptInput) string {
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	zone, _ := now.Zone()
	return now.Format("2006-01-02 Monday 15:04") + " " + zone + " (UTC" + now.Format("-07:00") + ")"
}

// unavailableMCPLine renders the sorted unavailable MCP servers, or "" when
// there are none.
func unavailableMCPLine(unavailable map[string]string) string {
	if len(unavailable) == 0 {
		return ""
	}
	names := make([]string, 0, len(unavailable))
	for name := range unavailable {
		names = append(names, name)
	}
	sort.Strings(names)
	servers := make([]string, 0, len(names))
	for _, name := range names {
		reason := unavailable[name]
		if runes := []rune(reason); len(runes) > 80 {
			reason = string(runes[:80])
		}
		servers = append(servers, name+" ("+reason+")")
	}
	return "unavailable MCP servers: " + strings.Join(servers, ", ")
}

func roster(entries []RosterEntry) string {
	lines := make([]string, 0, len(entries)+1)
	for _, entry := range entries {
		line := "- " + entry.Name
		if entry.Description != "" {
			line += ": " + entry.Description
		}
		var facts []string
		if entry.Knows != "" {
			facts = append(facts, "knows: "+entry.Knows)
		}
		if len(entry.Can) > 0 {
			facts = append(facts, "can: "+strings.Join(entry.Can, ", "))
		}
		if len(facts) > 0 {
			line += " (" + strings.Join(facts, "; ") + ")"
		}
		lines = append(lines, line)
	}
	lines = append(lines, "When a task fits a teammate's role, use the task tool to delegate it, and task_continue to follow up on it; this keeps each session focused on its own work. Pick the teammate whose knowledge and tools fit the work (research to one with web or knowledge, code changes to one with files and shell or Claude Code). For work in steps, pass earlier results on with task's context field (the session ids from earlier task results) instead of copying them. When the owner says who does what, including later steps (\"then @karin tests it\"), hand each step to that member when its turn comes and do not do it yourself. If a member cannot do its step (missing tool, error), tell the owner instead of quietly doing it for them.")
	return strings.Join(lines, "\n")
}

// discussionGuide tells a team lead how to run room discussions.
func discussionGuide(d DiscussionPrompt) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Room %q\n", d.Team)
	if d.Purpose != "" {
		fmt.Fprintf(&b, "Purpose: %s\n", d.Purpose)
	}
	b.WriteString("You lead this group room. The owner reads it like a group chat. The discussion tools may appear with a prefix (for example mcp__lana__discuss_start).\n\n## Discussions\n")
	if d.Mode == "ask" {
		b.WriteString("Open a discussion only when the owner asks for one (Discuss is on, or they say so, for example \"diskusikan\"). Otherwise answer yourself or delegate with task.\n")
	} else {
		b.WriteString("This room exists so members can weigh in. When the owner asks for a decision or a judgment that touches more than one member's area (should I…?, A or B?, is it worth it?, \"ambil ga?\", \"mending … atau …?\"), you must open a discussion with discuss_start before you answer, even if you could answer alone. Answer plain facts and small tasks yourself or delegate them with task. If the owner asks for a direct answer (\"jawab langsung\"), do not open one.\n")
	}
	fmt.Fprintf(&b, `- discuss_start: the topic, the members with the angle each covers, and an opening message to the owner (who you bring in and why). Put what you say to the room in the tool fields; do not repeat it as plain text.
- discuss_ask: ask one member with a short message that starts with @Name. Pass one member's point to another when they disagree (reply_to, quote). For a large room, ask everyone once in one step (parallel), then only the members who disagree.
- Stop when members agree, or when two replies in a row bring nothing new. A difference of priorities (values, not facts) is not settled by more rounds: end and put both views to the owner.
- The round limit is %d: each member can be asked at most that many times. `, d.Rounds)
	switch d.Extra {
	case "never":
		b.WriteString("Extra rounds are off.\n")
	case "ask":
		b.WriteString("discuss_more asks the owner for one more round; use it only when the last round brought something new and one concrete question is still open.\n")
	default:
		b.WriteString("discuss_more adds one round on its own once, then asks the owner; use it only when the last round brought something new and one concrete question is still open. Never more than 5 rounds.\n")
	}
	b.WriteString("- discuss_end: the reason, a one-sentence conclusion, agreed / still different / open points with the member each came from, each member's part, and notes worth keeping in room memory (decisions, facts, open questions; mark a note that replaces an older one). Then answer the owner in 2–4 sentences.\n")
	if d.Memory != "" {
		fmt.Fprintf(&b, "\n## Room memory\n%s\n", d.Memory)
	}
	return strings.TrimRight(b.String(), "\n")
}

func section(entries []string, limit int) string {
	text := Join(entries)
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + fmt.Sprintf("\n[truncated: %d/%d characters; consolidate with memory_write]", len(runes), limit)
}

// runtimeContext is the stable part of the runtime section: the agent, the
// channel, and the workspace. The date and the unavailable MCP servers moved to
// ContextBlock so the head prompt stays byte-stable (REQ-LTC-001).
func runtimeContext(in PromptInput) string {
	lines := []string{"- agent: " + in.Agent}
	if in.Channel != "" {
		lines = append(lines, "- channel: "+in.Channel)
	}
	if in.Workspace != "" {
		lines = append(lines, "- workspace: "+in.Workspace)
	}
	return strings.Join(lines, "\n")
}
