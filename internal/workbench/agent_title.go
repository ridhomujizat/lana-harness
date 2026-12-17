package workbench

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/claudeshare"
	"github.com/ridhomujizat/lana-harness/internal/sqlitex"
)

// AgentClaude is the claude agent label (spec 60).
const AgentClaude = "claude"

// agentTitleMaxRunes caps the conversation name kept from an agent.
const agentTitleMaxRunes = 200

// claudeTitleTailBytes is how much of the tail of a claude transcript is
// inspected for title records.
const claudeTitleTailBytes = 256 * 1024

// fileStamp identifies a file's cached state by its modification time and size,
// or ok=false when the file is missing.
type fileStamp struct {
	mod  time.Time
	size int64
	ok   bool
}

// statFileStamp reads the cache stamp of path. A missing or non-regular file
// gives ok=false.
func statFileStamp(path string) fileStamp {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return fileStamp{}
	}
	return fileStamp{mod: st.ModTime(), size: st.Size(), ok: true}
}

// equal reports whether two stamps describe the same file state.
func (s fileStamp) equal(o fileStamp) bool {
	if s.ok != o.ok || s.size != o.size {
		return false
	}
	if !s.ok {
		return true
	}
	return s.mod.Equal(o.mod)
}

// agentTitleCacheEntry holds the titles parsed from one source file while its
// stamp is unchanged. wal is the agy database's -wal sidecar stamp, and seen
// records which ids were already queried for this stamp.
type agentTitleCacheEntry struct {
	stamp  fileStamp
	wal    fileStamp
	titles map[string]string
	seen   map[string]bool
}

var (
	agentTitleMu          sync.Mutex
	agentTitleCache       = map[string]*agentTitleCacheEntry{}
	claudeTranscriptPaths = map[string]string{} // (folder, id) key -> transcript path, guarded by agentTitleMu
)

// dropAgentTitleCache forgets the cached titles of a source file path.
func dropAgentTitleCache(path string) {
	agentTitleMu.Lock()
	delete(agentTitleCache, path)
	agentTitleMu.Unlock()
}

// agentConversationTitle returns the name the agent gave its running
// conversation: Codex's thread_name from session_index.jsonl, agy's
// conversation title from conversation_summaries.db, or claude's title from its
// transcript. configDir is the pane's agent account folder when it runs on a
// named account, "" for the built-in account; home is the owner's home; env is
// the session environment, used for CLAUDE_CONFIG_DIR. It returns "" for
// another agent, an invalid id, an unknown conversation or any error.
func agentConversationTitle(label, id, configDir, home string, env []string) string {
	if label != AgentCodex && label != AgentAgy && label != AgentClaude {
		return ""
	}
	if id == "" {
		return ""
	}
	a, ok := adapterFor(label)
	if !ok || !a.validID(id) {
		return ""
	}
	var title string
	switch label {
	case AgentCodex:
		title = codexConversationTitle(id, configDir)
	case AgentAgy:
		title = agyConversationTitle(id, configDir, home)
	case AgentClaude:
		title = claudeConversationTitle(id, claudeConfigFolder(configDir, home, env))
	}
	return clipAgentTitle(title)
}

// clipAgentTitle trims spaces from a conversation title and caps it at
// agentTitleMaxRunes runes.
func clipAgentTitle(title string) string {
	title = strings.TrimSpace(title)
	if utf8.RuneCountInString(title) > agentTitleMaxRunes {
		title = string([]rune(title)[:agentTitleMaxRunes])
	}
	return title
}

// codexConversationTitle reads the title of Codex thread id from
// <CODEX_HOME>/session_index.jsonl, where the last line for a thread wins.
func codexConversationTitle(id, configDir string) string {
	home := configDir
	if home == "" {
		home = claudeshare.CodexOwnerHome()
	}
	if home == "" {
		return ""
	}
	path := filepath.Join(home, "session_index.jsonl")
	key := filepath.Clean(path)
	stamp := statFileStamp(path)
	if !stamp.ok {
		dropAgentTitleCache(key)
		return ""
	}
	agentTitleMu.Lock()
	entry := agentTitleCache[key]
	if entry != nil && entry.stamp.equal(stamp) && entry.titles != nil {
		title := entry.titles[id]
		agentTitleMu.Unlock()
		return title
	}
	agentTitleMu.Unlock()

	titles, err := readCodexSessionIndex(path)
	if err != nil {
		return ""
	}
	agentTitleMu.Lock()
	if agentTitleCache[key] == entry {
		agentTitleCache[key] = &agentTitleCacheEntry{stamp: stamp, titles: titles}
	}
	agentTitleMu.Unlock()
	return titles[id]
}

// readCodexSessionIndex parses a Codex session_index.jsonl file into id to
// thread_name, a later line for an id winning. Blank and malformed lines are
// skipped.
func readCodexSessionIndex(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	titles := map[string]string{}
	for _, line := range bytes.Split(data, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var rec struct {
			ID         string `json:"id"`
			ThreadName string `json:"thread_name"`
		}
		if json.Unmarshal(line, &rec) != nil || rec.ID == "" {
			continue
		}
		titles[rec.ID] = rec.ThreadName
	}
	return titles, nil
}

// claudeConversationTitle reads the title of claude conversation id from
// <folder>/projects/*/<id>.jsonl. A custom-title record beats an ai-title
// record, and the last non-empty line of each kind wins.
func claudeConversationTitle(id, folder string) string {
	if folder == "" {
		return ""
	}
	path := claudeTranscriptPath(id, folder)
	if path == "" {
		return ""
	}
	key := filepath.Clean(path)
	stamp := statFileStamp(path)
	if !stamp.ok {
		dropAgentTitleCache(key)
		return ""
	}
	agentTitleMu.Lock()
	entry := agentTitleCache[key]
	if entry != nil && entry.stamp.equal(stamp) && entry.titles != nil {
		title := entry.titles[id]
		agentTitleMu.Unlock()
		return title
	}
	agentTitleMu.Unlock()

	title, err := readClaudeTitle(path)
	if err != nil {
		return ""
	}
	agentTitleMu.Lock()
	if agentTitleCache[key] == entry {
		agentTitleCache[key] = &agentTitleCacheEntry{stamp: stamp, titles: map[string]string{id: title}}
	}
	agentTitleMu.Unlock()
	return title
}

// claudeTranscriptPath returns the transcript path for claude conversation id
// under folder, caching the resolved path per (folder, id) until it stops
// existing.
func claudeTranscriptPath(id, folder string) string {
	cacheKey := filepath.Clean(folder) + "\x00" + id
	agentTitleMu.Lock()
	cached := claudeTranscriptPaths[cacheKey]
	agentTitleMu.Unlock()
	if cached != "" && statFileStamp(cached).ok {
		return cached
	}
	matches, err := filepath.Glob(filepath.Join(folder, "projects", "*", id+".jsonl"))
	if err != nil || len(matches) == 0 {
		agentTitleMu.Lock()
		delete(claudeTranscriptPaths, cacheKey)
		agentTitleMu.Unlock()
		return ""
	}
	path := matches[0]
	agentTitleMu.Lock()
	claudeTranscriptPaths[cacheKey] = path
	agentTitleMu.Unlock()
	return path
}

// readClaudeTitle reads the tail of a claude transcript for its custom-title
// and ai-title records.
func readClaudeTitle(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	offset := st.Size() - claudeTitleTailBytes
	if offset < 0 {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(f, claudeTitleTailBytes))
	if err != nil {
		return "", err
	}
	if offset > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return "", nil
		}
		data = data[i+1:]
	}
	var customTitle, aiTitle string
	for _, line := range bytes.Split(data, []byte("\n")) {
		if !bytes.Contains(line, []byte(`"custom-title"`)) && !bytes.Contains(line, []byte(`"ai-title"`)) {
			continue
		}
		var rec struct {
			Type        string `json:"type"`
			CustomTitle string `json:"customTitle"`
			AITitle     string `json:"aiTitle"`
		}
		if json.Unmarshal(line, &rec) == nil {
			switch rec.Type {
			case "custom-title":
				if rec.CustomTitle != "" {
					customTitle = rec.CustomTitle
				}
			case "ai-title":
				if rec.AITitle != "" {
					aiTitle = rec.AITitle
				}
			}
		}
	}
	if customTitle != "" {
		return customTitle, nil
	}
	return aiTitle, nil
}

// agyConversationTitle reads the title of agy conversation id from
// <HOME>/.gemini/antigravity-cli/conversation_summaries.db, where HOME is the
// account HOME configDir or the owner's home.
func agyConversationTitle(id, configDir, home string) string {
	root := configDir
	if root == "" {
		root = home
	}
	if root == "" {
		return ""
	}
	path := filepath.Join(root, ".gemini", "antigravity-cli", "conversation_summaries.db")
	key := filepath.Clean(path)
	stamp := statFileStamp(path)
	if !stamp.ok {
		dropAgentTitleCache(key)
		return ""
	}
	wal := statFileStamp(path + "-wal")
	agentTitleMu.Lock()
	entry := agentTitleCache[key]
	if entry != nil && entry.stamp.equal(stamp) && entry.wal.equal(wal) &&
		entry.titles != nil && entry.seen[id] {
		title := entry.titles[id]
		agentTitleMu.Unlock()
		return title
	}
	agentTitleMu.Unlock()

	title, err := queryAgyConversationTitle(path, id)
	if err != nil {
		return ""
	}
	agentTitleMu.Lock()
	if agentTitleCache[key] == entry {
		cur := entry
		if cur == nil || !cur.stamp.equal(stamp) || !cur.wal.equal(wal) || cur.titles == nil {
			cur = &agentTitleCacheEntry{
				stamp: stamp, wal: wal,
				titles: map[string]string{}, seen: map[string]bool{},
			}
			agentTitleCache[key] = cur
		}
		if cur.seen == nil {
			cur.seen = map[string]bool{}
		}
		cur.titles[id] = title
		cur.seen[id] = true
	}
	agentTitleMu.Unlock()
	return title
}

// queryAgyConversationTitle reads the title of conversation id from agy's
// summaries database, opened read-only.
func queryAgyConversationTitle(dbPath, id string) (string, error) {
	db, err := openAgyTitleDB(dbPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	var title sql.NullString
	err = db.QueryRow(
		`SELECT title FROM conversation_summaries WHERE conversation_id = ?`, id,
	).Scan(&title)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return title.String, nil
}

// openAgyTitleDB opens an agy SQLite database read-only with a short busy
// timeout, so it never writes to a database agy is updating concurrently.
func openAgyTitleDB(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := (&url.URL{
		Scheme:   "file",
		Path:     abs,
		RawQuery: "mode=ro&_pragma=busy_timeout(500)&_pragma=query_only(1)",
	}).String()
	db, err := sqlitex.Open(dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}
