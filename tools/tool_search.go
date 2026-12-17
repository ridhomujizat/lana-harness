package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"strings"
	"unicode"

	"github.com/ridhomujizat/lana-harness/core"
)

var toolSearchSpec = json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Exact tool name(s) via select:<name1>,<name2>, or focused keywords."},"queries":{"type":"array","items":{"type":"string"},"description":"Optional list of tool names or keyword queries to load in a single call."},"limit":{"type":"integer","minimum":1,"maximum":10,"description":"Max results per keyword query, default 5."}}}`)

// toolSearchDescription is a static string: it never names an agent or a
// session, so the prompt prefix cache stays valid (spec 65 prefix cache).
const toolSearchDescription = "Load one or more deferred built-in or MCP tools in a single call. Prefer select:<name1>,<name2> when you know the tool names from the deferred list, or pass keywords / queries. Loaded tools become callable from your next step."

// Deferred tool search limits (API-DTL-003).
const (
	toolSearchDefaultLimit = 5
	toolSearchMaxLimit     = 10
)

// searchStopWords are ignored when deciding whether a query is fully satisfied
// by exact tool name matches.
var searchStopWords = map[string]bool{
	"and": true, "or": true, "the": true, "for": true, "to": true, "of": true,
	"with": true, "in": true, "on": true, "tool": true, "tools": true, "use": true,
	"load": true, "find": true, "need": true, "get": true,
	"dan": true, "atau": true, "untuk": true, "yang": true, "dengan": true, "buat": true, "pakai": true,
}

// builtinAliases maps unambiguous localized words to canonical built-in tool
// names so multilingual queries hit exact matches without pulling noise.
var builtinAliases = map[string]string{
	"kalender": "calendar",
	"jadwal":   "calendar",
	"otomasi":  "workflow",
}

type toolSearchTool struct{}

// NewToolSearch creates the tool_search tool.
func NewToolSearch() core.Tool { return &toolSearchTool{} }

func (t *toolSearchTool) Spec() core.ToolSpec {
	return core.ToolSpec{Name: "tool_search", Description: toolSearchDescription, InputSchema: toolSearchSpec}
}

// Risk is read: tool_search only reads the deferred specs and loads names.
func (t *toolSearchTool) Risk(json.RawMessage) core.Risk { return core.RiskRead }

func (t *toolSearchTool) Call(_ context.Context, tc core.ToolCtx, raw json.RawMessage) (core.ToolOutput, error) {
	var in struct {
		Query   string   `json:"query"`
		Queries []string `json:"queries"`
		Limit   int      `json:"limit"`
	}
	if err := decodeInput(raw, &in); err != nil {
		return inputErrorOutput(err)
	}
	if len(tc.DeferredTools) == 0 {
		return errorOutput("no deferred tools")
	}

	rawQueries := make([]string, 0, 1+len(in.Queries))
	if q := strings.TrimSpace(in.Query); q != "" {
		rawQueries = append(rawQueries, q)
	}
	for _, q := range in.Queries {
		if trimmed := strings.TrimSpace(q); trimmed != "" {
			rawQueries = append(rawQueries, trimmed)
		}
	}
	if len(rawQueries) == 0 {
		return inputErrorOutput(errMissingQuery)
	}

	explicitLimit := in.Limit > 0
	limit := searchLimit(in.Limit)
	var found []core.ToolSpec
	var notFound []string
	seenFound := map[string]bool{}
	seenMissing := map[string]bool{}

	addFound := func(specs []core.ToolSpec) {
		for _, spec := range specs {
			if seenFound[spec.Name] {
				continue
			}
			seenFound[spec.Name] = true
			found = append(found, spec)
		}
	}
	addMissing := func(names []string) {
		for _, name := range names {
			if seenMissing[name] {
				continue
			}
			seenMissing[name] = true
			notFound = append(notFound, name)
		}
	}

	for _, query := range rawQueries {
		if list, ok := selectQuery(query); ok {
			f, nf := selectDeferred(tc.DeferredTools, list)
			addFound(f)
			addMissing(nf)
			continue
		}
		if exact := exactNameMatches(tc.DeferredTools, query); len(exact) > 0 {
			addFound(exact)
			continue
		}
		addFound(keywordDeferred(tc.DeferredTools, query, limit, explicitLimit))
	}

	if len(found) == 0 {
		return successOutput(noDeferredMatch(notFound))
	}

	alreadySet := make(map[string]bool, len(tc.LoadedTools))
	for _, name := range tc.LoadedTools {
		alreadySet[name] = true
	}
	var newlyLoaded []core.ToolSpec
	var alreadyLoaded []string
	for _, spec := range found {
		if alreadySet[spec.Name] {
			alreadyLoaded = append(alreadyLoaded, spec.Name)
			continue
		}
		newlyLoaded = append(newlyLoaded, spec)
	}

	if len(newlyLoaded) == 0 {
		return successOutput(alreadyLoadedOutput(alreadyLoaded, notFound))
	}

	names := make([]string, 0, len(newlyLoaded))
	for _, spec := range newlyLoaded {
		names = append(names, spec.Name)
	}
	var text string
	if tc.NativeToolLoading {
		text = compactDeferredToolsOutput(newlyLoaded, alreadyLoaded, notFound)
	} else {
		text = deferredToolsOutput(newlyLoaded, notFound)
		if len(alreadyLoaded) > 0 {
			text = "Already loaded: " + strings.Join(alreadyLoaded, ", ") + ".\n\n" + text
		}
	}
	return core.ToolOutput{Status: core.ToolStatusSuccess, Output: text, Loaded: names}, nil
}

var errMissingQuery = &missingQueryError{}

type missingQueryError struct{}

func (*missingQueryError) Error() string { return "query or queries is required" }

// exactNameMatches extracts tools whose exact name (or unique bare MCP tool
// name, or unambiguous alias) appears directly in query. When every meaningful
// token matches an exact tool (or at least one exact match is found for a short
// query), it returns only those exact tools so unrelated low-score tools are
// never pulled in.
func exactNameMatches(tools []core.ToolSpec, query string) []core.ToolSpec {
	tokens := splitIdentifierTokens(query)
	if len(tokens) == 0 {
		return nil
	}
	var matches []core.ToolSpec
	seen := map[string]bool{}
	meaningful := 0
	matchedTokens := 0
	for _, tok := range tokens {
		if searchStopWords[tok] {
			continue
		}
		meaningful++
		candidate := tok
		if alias, ok := builtinAliases[tok]; ok {
			candidate = alias
		}
		if spec, ok := resolveDeferred(tools, candidate); ok {
			matchedTokens++
			if !seen[spec.Name] {
				seen[spec.Name] = true
				matches = append(matches, spec)
			}
		}
	}
	if len(matches) == 0 {
		return nil
	}
	// If all meaningful tokens matched exact tool names (e.g. "calendar and
	// workflow", "calendar, workflow"), or at least half of a focused query
	// matched exact tool names (e.g. "calendar reminder", "create workflow"),
	// return only those exact matches.
	if matchedTokens == meaningful || (meaningful <= 4 && matchedTokens*2 >= meaningful) {
		return matches
	}
	return nil
}

// splitIdentifierTokens lowercases s and splits on characters other than
// letters, digits, underscores, and hyphens so full tool names like
// "knowledge_write" and "mcp__kerjan__create_ticket" stay intact.
func splitIdentifierTokens(s string) []string {
	fields := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-'
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.Trim(f, "-_")
		if len([]rune(f)) >= 2 {
			out = append(out, f)
		}
	}
	return out
}

// selectQuery reports whether query is the select: form and returns the
// comma-separated name list after the prefix.
func selectQuery(query string) (string, bool) {
	const prefix = "select:"
	if len(query) < len(prefix) || !strings.EqualFold(query[:len(prefix)], prefix) {
		return "", false
	}
	return query[len(prefix):], true
}

// selectDeferred resolves a select: list. It returns the matched tools in list
// order, deduplicated, and the names that matched no deferred tool.
func selectDeferred(tools []core.ToolSpec, list string) (found []core.ToolSpec, notFound []string) {
	seen := map[string]bool{}
	missing := map[string]bool{}
	for _, raw := range strings.Split(list, ",") {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		spec, ok := resolveDeferred(tools, name)
		if !ok {
			if !missing[name] {
				missing[name] = true
				notFound = append(notFound, name)
			}
			continue
		}
		if seen[spec.Name] {
			continue
		}
		seen[spec.Name] = true
		found = append(found, spec)
	}
	return found, notFound
}

// resolveDeferred matches one select: name. A full name matches exactly; a bare
// tool part matches when exactly one deferred tool has it.
func resolveDeferred(tools []core.ToolSpec, name string) (core.ToolSpec, bool) {
	for _, spec := range tools {
		if spec.Name == name {
			return spec, true
		}
	}
	match := -1
	for i, spec := range tools {
		if _, tool, ok := splitDeferredName(spec.Name); ok && tool == name {
			if match >= 0 {
				return core.ToolSpec{}, false
			}
			match = i
		}
	}
	if match >= 0 {
		return tools[match], true
	}
	return core.ToolSpec{}, false
}

// keywordDeferred ranks tools by keyword score and returns the best limit with
// a score above zero. When explicitLimit is false and a strong name match
// exists (topScore >= 3), weak description-only matches below the relevance
// threshold are filtered out so unrelated tools are not loaded. Ties keep name
// order.
func keywordDeferred(tools []core.ToolSpec, query string, limit int, explicitLimit bool) []core.ToolSpec {
	words := splitWords(query, 2)
	if len(words) == 0 {
		return nil
	}
	type scored struct {
		spec  core.ToolSpec
		score int
	}
	ranked := make([]scored, 0, len(tools))
	for _, spec := range tools {
		if score := deferredScore(spec, words); score > 0 {
			ranked = append(ranked, scored{spec: spec, score: score})
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].spec.Name < ranked[j].spec.Name
	})
	if len(ranked) == 0 {
		return nil
	}
	if !explicitLimit && ranked[0].score >= 3 {
		minScore := max(2, (ranked[0].score+1)/2)
		filtered := ranked[:0]
		for _, item := range ranked {
			if item.score >= minScore {
				filtered = append(filtered, item)
			}
		}
		ranked = filtered
	}
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	out := make([]core.ToolSpec, 0, len(ranked))
	for _, item := range ranked {
		out = append(out, item.spec)
	}
	return out
}

// deferredScore sums the per-word score of one tool: 3 when a word of its tool
// name equals the query word, 2 when its server name (or built-in name)
// contains it, 1 when its description contains it.
func deferredScore(spec core.ToolSpec, words []string) int {
	server, tool, isMCP := splitDeferredName(spec.Name)
	if !isMCP {
		tool = spec.Name
	}
	toolWords := splitWords(tool, 1)
	toolLower := strings.ToLower(tool)
	description := strings.ToLower(spec.Description)
	score := 0
	for _, word := range words {
		exactToolWord := false
		for _, candidate := range toolWords {
			if candidate == word {
				score += 3
				exactToolWord = true
				break
			}
		}
		if isMCP {
			if server != "" && strings.Contains(server, word) {
				score += 2
			}
		} else if !exactToolWord && strings.Contains(toolLower, word) {
			score += 2
		}
		if strings.Contains(description, word) {
			score += 1
		}
	}
	return score
}

// splitDeferredName splits mcp__<server>__<tool> into its server and tool parts.
// ok is false for any other name.
func splitDeferredName(name string) (server, tool string, ok bool) {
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

// splitWords lowercases s and splits it on non-alphanumeric characters,
// dropping words shorter than min.
func splitWords(s string, min int) []string {
	fields := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if len([]rune(field)) >= min {
			out = append(out, field)
		}
	}
	return out
}

// searchLimit clamps the requested limit: 0 or less is the default 5, more than
// 10 is capped at 10 (API-DTL-003).
func searchLimit(limit int) int {
	switch {
	case limit <= 0:
		return toolSearchDefaultLimit
	case limit > toolSearchMaxLimit:
		return toolSearchMaxLimit
	default:
		return limit
	}
}

// compactDeferredToolsOutput renders a brief confirmation for native turns
// where full ToolSpecs are attached to the next step's tool list, avoiding
// duplicating raw JSON schemas in conversation history.
func compactDeferredToolsOutput(tools []core.ToolSpec, alreadyLoaded, notFound []string) string {
	names := make([]string, 0, len(tools))
	lines := make([]string, 0, len(tools)+3)
	for _, spec := range tools {
		names = append(names, spec.Name)
		summary := firstSentence(spec.Description)
		if summary != "" {
			lines = append(lines, "- "+spec.Name+": "+summary)
		} else {
			lines = append(lines, "- "+spec.Name)
		}
	}
	body := strings.Join(lines, "\n")
	if len(alreadyLoaded) > 0 {
		body += "\n\nAlready loaded: " + strings.Join(alreadyLoaded, ", ") + "."
	}
	if len(notFound) > 0 {
		body += "\n\nNot found: " + strings.Join(notFound, ", ")
	}
	return body + "\n\nLoaded: " + strings.Join(names, ", ") + ". Their schemas are now active in your tool list; call them directly in your next step."
}

func alreadyLoadedOutput(alreadyLoaded, notFound []string) string {
	msg := "Already loaded: " + strings.Join(alreadyLoaded, ", ") + ". Call them directly."
	if len(notFound) > 0 {
		msg += "\n\nNot found: " + strings.Join(notFound, ", ")
	}
	return msg
}

func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if i := strings.Index(s, ". "); i > 0 {
		return s[:i+1]
	}
	runes := []rune(s)
	if len(runes) > 140 {
		return string(runes[:140]) + "…"
	}
	return s
}

// deferredToolsOutput renders one block per tool per API-DTL-003, then the
// not-found names, then the final loaded line.
func deferredToolsOutput(tools []core.ToolSpec, notFound []string) string {
	blocks := make([]string, 0, len(tools))
	names := make([]string, 0, len(tools))
	for _, spec := range tools {
		names = append(names, spec.Name)
		blocks = append(blocks, "## "+spec.Name+"\n"+spec.Description+"\nInput schema: "+compactSchema(spec.InputSchema))
	}
	body := strings.Join(blocks, "\n\n")
	if len(notFound) > 0 {
		body += "\n\nNot found: " + strings.Join(notFound, ", ")
	}
	return body + "\n\nLoaded: " + strings.Join(names, ", ") + ". Call them directly in your next step."
}

// noDeferredMatch is the success result when nothing matched. notFound lists
// the select: names that matched no deferred tool.
func noDeferredMatch(notFound []string) string {
	message := "No deferred tool matched. Try other words, or select:<name> with a full name or a unique tool name."
	if len(notFound) > 0 {
		message = "No deferred tool matched: not found: " + strings.Join(notFound, ", ") + ". Try other words, or select:<name> with a full name or a unique tool name."
	}
	return message
}

// compactSchema returns the input schema as compact JSON.
func compactSchema(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "{}"
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}
	return buf.String()
}
