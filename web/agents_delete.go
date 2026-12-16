package web

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
	"github.com/ridhomujizat/lana-harness/internal/workflow"
)

// agentDeleteWorkflow is one reassigned workflow in the delete response.
type agentDeleteWorkflow struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// agentDeleteDetached lists the references detached with the deleted agent.
type agentDeleteDetached struct {
	Routes         int                   `json:"routes"`
	TeamsUpdated   []string              `json:"teams_updated"`
	TeamsDeleted   []string              `json:"teams_deleted"`
	SubagentOf     []string              `json:"subagent_of"`
	KnowledgeAgent bool                  `json:"knowledge_agent"`
	Workflows      []agentDeleteWorkflow `json:"workflows"`
}

// agentDeleteResponse is the DELETE /v1/agents/{name} response body.
type agentDeleteResponse struct {
	Name            string              `json:"name"`
	Deleted         bool                `json:"deleted"`
	Version         string              `json:"version"`
	RestartRequired bool                `json:"restart_required"`
	Detached        agentDeleteDetached `json:"detached"`
}

// handleDeleteAgent removes an agent and detaches every config reference to it
// in the same write. expected_version is a query parameter because this API
// gives DELETE no body; dry_run=1 computes the result without writing.
func (s *Server) handleDeleteAgent(w http.ResponseWriter, r *http.Request) {
	store := s.configStoreOrError(w)
	if store == nil {
		return
	}
	name := r.PathValue("name")
	if !agenthome.ValidName(name) {
		writeAPIError(w, http.StatusNotFound, "not_found", "agent is not configured")
		return
	}
	dryRun := r.URL.Query().Get("dry_run") == "1"
	expected := r.URL.Query().Get("expected_version")
	if expected == "" && !dryRun {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "expected_version is required")
		return
	}
	// The lana agent is protected before the config checks below, so the rule
	// holds even when lana is not in the file. The request checks above run
	// first, so a malformed DELETE is still reported as such.
	if name == "lana" {
		writeAPIError(w, http.StatusConflict, "protected_agent", "the lana agent cannot be deleted")
		return
	}

	configWriteMu.Lock()
	defer configWriteMu.Unlock()

	file, err := store.ConfigFile(r.Context())
	if err != nil {
		s.logger.Error("web: read config before agent delete", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if !file.Exists {
		writeAPIError(w, http.StatusConflict, "config_missing", "config.toml does not exist")
		return
	}
	if expected != "" && file.Version != expected {
		writeAPIError(w, http.StatusConflict, "stale_version", "config.toml changed since it was loaded")
		return
	}
	tables, err := parseAgentTables(file.Raw)
	if err != nil {
		s.logger.Error("web: parse config before agent delete", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if _, exists := tables[name]; !exists {
		writeAPIError(w, http.StatusNotFound, "not_found", "agent is not configured")
		return
	}
	document, err := parseTeamDocument(file.Raw)
	if err != nil {
		s.logger.Error("web: parse teams before agent delete", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	knowledge, err := parseKnowledgeTable(file.Raw)
	if err != nil {
		s.logger.Error("web: parse knowledge before agent delete", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	teamEdits, teamsUpdated, teamsDeleted, deletedTeams := detachTeams(name, document.Teams)
	subagentAgents := detachSubagentNames(name, tables)
	knowledgeAgent := knowledge != nil && mapAgentString(knowledge, "agent") == name
	workflowCandidates := s.workflowsGuardian(r.Context(), name)

	candidate := file.Raw
	// Routes go first: a route may point at the agent or at a team this delete
	// removes, and every later candidate must stay valid for config.Check.
	candidate, routesRemoved, err := removeAgentRoutes(r.Context(), agentChecker(store), candidate, name, deletedTeams)
	if err != nil {
		s.writeAgentSaveError(w, "delete agent", err)
		return
	}
	for _, edit := range teamEdits {
		previous := candidate
		next, _, err := webfiles.RewriteTable(r.Context(), agentChecker(store), candidate, teamHeader(edit.name), edit.table)
		if err != nil {
			s.writeAgentSaveError(w, "delete agent", err)
			return
		}
		if edit.table == "" && len(next) < len(previous) {
			next = dropBlankLineBeforeRemovedTable(previous, next)
		}
		candidate = next
	}
	for _, agentName := range subagentAgents {
		record := agentRecordFromMap(tables[agentName])
		record.Subagents = removeAllStrings(record.Subagents, name)
		next, _, err := webfiles.RewriteTable(r.Context(), agentChecker(store), candidate, "[agents."+agentName+"]", renderAgentTable(agentName, record))
		if err != nil {
			s.writeAgentSaveError(w, "delete agent", err)
			return
		}
		candidate = next
	}
	if knowledgeAgent {
		next, _, err := webfiles.RewriteTable(r.Context(), agentChecker(store), candidate, "[knowledge]", renderKnowledgeTable(knowledge))
		if err != nil {
			s.writeAgentSaveError(w, "delete agent", err)
			return
		}
		candidate = next
	}
	previous := candidate
	candidate, changed, err := webfiles.RewriteTable(r.Context(), agentChecker(store), candidate, "[agents."+name+"]", "")
	if err != nil {
		s.writeAgentSaveError(w, "delete agent", err)
		return
	}
	if len(candidate) < len(previous) {
		candidate = dropBlankLineBeforeRemovedTable(previous, candidate)
	}

	response := agentDeleteResponse{
		Name:    name,
		Deleted: !dryRun,
		Version: file.Version,
		Detached: agentDeleteDetached{
			Routes:         routesRemoved,
			TeamsUpdated:   teamsUpdated,
			TeamsDeleted:   teamsDeleted,
			SubagentOf:     subagentAgents,
			KnowledgeAgent: knowledgeAgent,
			Workflows:      []agentDeleteWorkflow{},
		},
	}
	if dryRun {
		response.Detached.Workflows = workflowCandidates
		writeJSON(w, http.StatusOK, response)
		return
	}

	if err := store.ConfigWrite(r.Context(), candidate); err != nil {
		s.logger.Error("web: write config for agent delete", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	applied := s.applyLiveConfig(r.Context(), store, candidate)
	s.auditSave("agent.delete", agentConfigPath(file, s.agentHome()), name, changed)
	response.Version = webfiles.ConfigVersion(candidate)
	response.RestartRequired = !applied

	// The home folder is removed only after the config write succeeds. A
	// failure here leaves the config as written; it is logged and the request
	// still succeeds.
	if home := s.agentHome(); home != "" {
		if err := os.RemoveAll(agenthome.Paths(home, name).Dir); err != nil {
			s.logger.Error("web: remove agent home", "agent", name, "error", err)
		}
	}
	response.Detached.Workflows = s.reassignWorkflows(r.Context(), workflowCandidates)
	writeJSON(w, http.StatusOK, response)
}

// teamEdit is one changed or removed [teams.<name>] table; an empty table
// removes it.
type teamEdit struct {
	name  string
	table string
}

// detachTeams removes the agent from every team that names it. A team whose
// lead leaves promotes its first remaining member; a team with no lead or no
// members left is removed. The returned names are sorted and non-nil.
func detachTeams(name string, teams map[string]map[string]any) ([]teamEdit, []string, []string, map[string]bool) {
	edits := make([]teamEdit, 0)
	updated := []string{}
	deleted := []string{}
	deletedTeams := map[string]bool{}
	for teamName, table := range teams {
		record := teamRecordFromMap(table)
		if record.Lead != name && !containsString(record.Members, name) {
			continue
		}
		members := removeAllStrings(record.Members, name)
		lead := record.Lead
		if lead == name {
			if len(members) > 0 {
				lead, members = members[0], members[1:]
			} else {
				lead = ""
			}
		}
		if lead == "" || len(members) == 0 {
			deletedTeams[teamName] = true
			deleted = append(deleted, teamName)
			edits = append(edits, teamEdit{name: teamName})
			continue
		}
		record.Lead, record.Members = lead, members
		updated = append(updated, teamName)
		edits = append(edits, teamEdit{name: teamName, table: renderTeamTable(teamName, record)})
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].name < edits[j].name })
	sort.Strings(updated)
	sort.Strings(deleted)
	return edits, updated, deleted, deletedTeams
}

// detachSubagentNames removes name from every other agent's subagents list and
// returns the changed agent names, sorted.
func detachSubagentNames(name string, tables map[string]map[string]any) []string {
	changed := []string{}
	for agentName, table := range tables {
		if agentName == name {
			continue
		}
		record := agentRecordFromMap(table)
		if containsString(record.Subagents, name) {
			changed = append(changed, agentName)
		}
	}
	sort.Strings(changed)
	return changed
}

// workflowsGuardian lists the workflows whose guardian is name, sorted by id.
// A missing or failing workflow port leaves the list empty; it never fails the
// delete.
func (s *Server) workflowsGuardian(ctx context.Context, name string) []agentDeleteWorkflow {
	refs := []agentDeleteWorkflow{}
	backend := s.workflowsBackend()
	if backend == nil {
		return refs
	}
	overview, err := backend.Overview(ctx)
	if err != nil {
		s.logger.Error("web: list workflows before agent delete", "error", err)
		return refs
	}
	for _, summary := range overview.Workflows {
		if summary.Guardian == name {
			refs = append(refs, agentDeleteWorkflow{ID: summary.ID, Name: summary.Name})
		}
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].ID < refs[j].ID })
	return refs
}

// reassignWorkflows hands the given workflows to lana after the config write. A
// failure is logged and leaves that workflow out of the response; it never
// fails the delete.
func (s *Server) reassignWorkflows(ctx context.Context, candidates []agentDeleteWorkflow) []agentDeleteWorkflow {
	reassigned := []agentDeleteWorkflow{}
	backend := s.workflowsBackend()
	if backend == nil {
		return reassigned
	}
	guardian := "lana"
	for _, ref := range candidates {
		if _, err := backend.Update(ctx, ref.ID, workflow.UpdateInput{Guardian: &guardian}); err != nil {
			s.logger.Error("web: reassign workflow guardian", "workflow", ref.ID, "error", err)
			continue
		}
		reassigned = append(reassigned, ref)
	}
	return reassigned
}

// parseKnowledgeTable returns the [knowledge] table, or nil when it is absent.
func parseKnowledgeTable(raw []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	var root map[string]any
	if err := toml.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	table, _ := root["knowledge"].(map[string]any)
	return table, nil
}

// renderKnowledgeTable renders the [knowledge] table without its agent key.
func renderKnowledgeTable(table map[string]any) string {
	var b strings.Builder
	b.WriteString("[knowledge]\n")
	for _, key := range []string{"path", "embedding_provider", "embedding_model", "consolidate_at"} {
		if value, ok := table[key].(string); ok {
			fmt.Fprintf(&b, "%s = %s\n", key, agentTOMLString(value))
		}
	}
	for _, key := range []string{"auto_recall", "journal"} {
		if value, ok := table[key].(bool); ok {
			fmt.Fprintf(&b, "%s = %t\n", key, value)
		}
	}
	return b.String()
}

// removeAllStrings returns values without every occurrence of drop.
func removeAllStrings(values []string, drop string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value != drop {
			out = append(out, value)
		}
	}
	return out
}

// routeEntrySpan is the byte range [start, end) of one [[routes]] entry.
type routeEntrySpan struct {
	start int
	end   int
}

// routeSourceLine is one source line with its byte range, including the line
// ending.
type routeSourceLine struct {
	start int
	end   int
}

// routeScanState tracks the multi-line state that hides a table header.
type routeScanState struct {
	multiBasic   bool
	multiLiteral bool
	arrayDepth   int
}

func (s routeScanState) topLevel() bool {
	return !s.multiBasic && !s.multiLiteral && s.arrayDepth == 0
}

// removeAgentRoutes removes every [[routes]] entry that names the agent or a
// team this delete removes. The count is the entries that named the agent
// itself; a route detached because its team went is listed through
// teams_deleted instead. It validates the result with check.
func removeAgentRoutes(ctx context.Context, check func(context.Context, []byte) error, data []byte, name string, deletedTeams map[string]bool) ([]byte, int, error) {
	spans := findRouteEntrySpans(data)
	if len(spans) == 0 {
		return data, 0, nil
	}
	type removal struct{ start, end int }
	removals := make([]removal, 0, len(spans))
	removedForAgent := 0
	for _, span := range spans {
		drop, direct := routeEntryDrops(data[span.start:span.end], name, deletedTeams)
		if !drop {
			continue
		}
		if direct {
			removedForAgent++
		}
		start := span.start
		// A blank separator before the entry goes with it.
		if start > 1 && data[start-1] == '\n' && data[start-2] == '\n' {
			start--
		} else if start == 1 && data[0] == '\n' {
			start = 0
		}
		removals = append(removals, removal{start: start, end: span.end})
	}
	if len(removals) == 0 {
		return data, 0, nil
	}
	out := make([]byte, 0, len(data))
	last := 0
	for _, item := range removals {
		if item.start < last {
			item.start = last
		}
		out = append(out, data[last:item.start]...)
		last = item.end
	}
	out = append(out, data[last:]...)
	if err := check(ctx, out); err != nil {
		return nil, 0, err
	}
	return out, removedForAgent, nil
}

// routeEntryDrops reports whether one [[routes]] entry must go: it names the
// agent or a removed team. direct is true when it names the agent itself.
func routeEntryDrops(entry []byte, name string, deletedTeams map[string]bool) (drop, direct bool) {
	var document struct {
		Routes []core.RouteConfig `toml:"routes"`
	}
	if err := toml.Unmarshal(entry, &document); err != nil {
		return false, false
	}
	for _, route := range document.Routes {
		if route.Agent == name {
			return true, true
		}
		if deletedTeams[route.Agent] {
			drop = true
		}
	}
	return drop, false
}

// findRouteEntrySpans returns the byte range of each [[routes]] entry. An entry
// ends at the next table header or at EOF; trailing blank and comment lines stay
// outside the span.
func findRouteEntrySpans(data []byte) []routeEntrySpan {
	lines := splitRouteSourceLines(data)
	type routeHeader struct {
		line  int
		route bool
	}
	headers := make([]routeHeader, 0, 8)
	state := routeScanState{}
	for index, line := range lines {
		text := string(data[line.start:line.end])
		if state.topLevel() {
			if headerName, array, ok := parseRouteTableHeader(text); ok {
				headers = append(headers, routeHeader{line: index, route: headerName == "routes" && array})
				continue
			}
		}
		state.scanLine(text)
	}
	spans := make([]routeEntrySpan, 0, len(headers))
	for index, header := range headers {
		if !header.route {
			continue
		}
		limit := len(lines)
		end := len(data)
		if index+1 < len(headers) {
			limit = headers[index+1].line
			end = lines[limit].start
		}
		// Trailing blank and comment lines stay outside the entry.
		for last := limit - 1; last > header.line; last-- {
			text := string(data[lines[last].start:lines[last].end])
			trimmed := strings.TrimSpace(text)
			if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
				break
			}
			end = lines[last].start
		}
		spans = append(spans, routeEntrySpan{start: lines[header.line].start, end: end})
	}
	return spans
}

// parseRouteTableHeader parses one line as a TOML table header.
func parseRouteTableHeader(line string) (name string, array, ok bool) {
	text := strings.TrimSpace(line)
	if text == "" || text[0] != '[' {
		return "", false, false
	}
	array = strings.HasPrefix(text, "[[")
	rest := text[1:]
	if array {
		rest = text[2:]
	}
	for i := 0; i < len(rest); {
		switch rest[i] {
		case '"':
			next, valid := skipRouteBasicString(rest, i)
			if !valid {
				return "", false, false
			}
			i = next
		case '\'':
			next, valid := skipRouteLiteralString(rest, i)
			if !valid {
				return "", false, false
			}
			i = next
		case ']':
			closeLen := 1
			if array {
				if !strings.HasPrefix(rest[i:], "]]") {
					return "", false, false
				}
				closeLen = 2
			}
			after := strings.TrimSpace(rest[i+closeLen:])
			if after != "" && !strings.HasPrefix(after, "#") {
				return "", false, false
			}
			return strings.TrimSpace(rest[:i]), array, true
		default:
			i++
		}
	}
	return "", false, false
}

// scanLine updates the multi-line state of one line.
func (s *routeScanState) scanLine(line string) {
	for i := 0; i < len(line); {
		if s.multiBasic {
			if line[i] == '\\' {
				i += 2
				continue
			}
			if strings.HasPrefix(line[i:], `"""`) {
				s.multiBasic = false
				i += 3
				continue
			}
			i++
			continue
		}
		if s.multiLiteral {
			if strings.HasPrefix(line[i:], `'''`) {
				s.multiLiteral = false
				i += 3
				continue
			}
			i++
			continue
		}
		switch line[i] {
		case '#':
			return
		case '"':
			if strings.HasPrefix(line[i:], `"""`) {
				s.multiBasic = true
				i += 3
				continue
			}
			next, ok := skipRouteBasicString(line, i)
			if !ok {
				return
			}
			i = next
		case '\'':
			if strings.HasPrefix(line[i:], `'''`) {
				s.multiLiteral = true
				i += 3
				continue
			}
			next, ok := skipRouteLiteralString(line, i)
			if !ok {
				return
			}
			i = next
		case '[':
			s.arrayDepth++
			i++
		case ']':
			if s.arrayDepth > 0 {
				s.arrayDepth--
			}
			i++
		default:
			i++
		}
	}
}

func skipRouteBasicString(s string, i int) (int, bool) {
	for i++; i < len(s); {
		switch s[i] {
		case '\\':
			i += 2
		case '"':
			return i + 1, true
		default:
			i++
		}
	}
	return 0, false
}

func skipRouteLiteralString(s string, i int) (int, bool) {
	for i++; i < len(s); i++ {
		if s[i] == '\'' {
			return i + 1, true
		}
	}
	return 0, false
}

func splitRouteSourceLines(data []byte) []routeSourceLine {
	lines := make([]routeSourceLine, 0, 16)
	start := 0
	for i, b := range data {
		if b == '\n' {
			lines = append(lines, routeSourceLine{start: start, end: i + 1})
			start = i + 1
		}
	}
	if start < len(data) {
		lines = append(lines, routeSourceLine{start: start, end: len(data)})
	}
	return lines
}
