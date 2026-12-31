package agentcontrol

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

const (
	// storeVersion is the shape of coding-agents.json (design persistence).
	storeVersion = 1
	// storeName is the file inside <LANA_HOME>/workbench.
	storeName = "coding-agents.json"
	// maxAnswers is how many answers a record keeps (design persistence).
	maxAnswers = 200
	// retention is how long an ended record stays before it is removed.
	retention = 30 * 24 * time.Hour
)

// storeFile is the JSON document of coding-agents.json.
type storeFile struct {
	Version int                   `json:"version"`
	Records []*Record             `json:"records"`
	Chats   map[string]*ChatState `json:"chats,omitempty"`
}

// storePath returns <LANA_HOME>/workbench/coding-agents.json.
func storePath(home string) string {
	return filepath.Join(home, "workbench", storeName)
}

// emptyStore returns a fresh store document.
func emptyStore() *storeFile {
	return &storeFile{Version: storeVersion, Records: []*Record{}, Chats: map[string]*ChatState{}}
}

// loadStore reads the store file. A missing file is an empty store. A file
// that cannot be read, parsed, or carries another version is renamed aside
// with ".bad" and an error is returned so the caller logs it; the returned
// document is empty so no old session can be steered (design failure table).
func loadStore(home string, log *slog.Logger) (*storeFile, error) {
	path := storePath(home)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return emptyStore(), nil
		}
		return emptyStore(), err
	}
	var doc storeFile
	if err := json.Unmarshal(data, &doc); err != nil {
		return emptyStore(), quarantineStore(path, log, err)
	}
	if doc.Version != storeVersion {
		return emptyStore(), quarantineStore(path, log, fmt.Errorf("unsupported version %d", doc.Version))
	}
	doc.recordsClean()
	return &doc, nil
}

// recordsClean drops nil records, caps the answer logs and keeps the chats map
// non-nil.
func (d *storeFile) recordsClean() {
	if d.Records == nil {
		d.Records = []*Record{}
	}
	cleaned := d.Records[:0]
	seen := map[string]bool{}
	for _, rec := range d.Records {
		if rec == nil || rec.ID == "" || seen[rec.ID] {
			continue
		}
		seen[rec.ID] = true
		if len(rec.Answers) > maxAnswers {
			rec.Answers = rec.Answers[len(rec.Answers)-maxAnswers:]
		}
		if rec.Ask != nil && rec.Ask.Options == nil {
			rec.Ask.Options = []AskOption{}
		}
		cleaned = append(cleaned, rec)
	}
	d.Records = cleaned
	if d.Chats == nil {
		d.Chats = map[string]*ChatState{}
	}
}

// quarantineStore renames a bad store file aside, keeping it as ".bad" (with a
// timestamp suffix when that name is taken), and reports the cause.
func quarantineStore(path string, log *slog.Logger, cause error) error {
	bad := path + ".bad"
	if _, err := os.Stat(bad); err == nil {
		bad = fmt.Sprintf("%s.bad-%d", path, time.Now().Unix())
	}
	if err := os.Rename(path, bad); err != nil {
		if log != nil {
			log.Warn("agentcontrol: quarantine store file", "path", path, "error", err)
		}
		return fmt.Errorf("%s: %w", storeName, cause)
	}
	if log != nil {
		log.Warn("agentcontrol: store file kept aside", "path", bad, "reason", cause.Error())
	}
	return fmt.Errorf("%s: %w (kept as %s)", storeName, cause, filepath.Base(bad))
}

// writeStore replaces coding-agents.json atomically: a temp file in the same
// folder, mode 0600, fsynced, then renamed over it.
func writeStore(home string, doc *storeFile) error {
	if doc.Records == nil {
		doc.Records = []*Record{}
	}
	doc.Version = storeVersion
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	dir := filepath.Join(home, "workbench")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".coding-agents-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, storePath(home))
}

// pruneRecords drops ended records older than retention and reports their ids.
func pruneRecords(records []*Record, now time.Time) ([]*Record, []string) {
	kept := make([]*Record, 0, len(records))
	var removed []string
	for _, rec := range records {
		if rec.EndedAt != nil && ended(rec.State) && now.Sub(*rec.EndedAt) >= retention {
			removed = append(removed, rec.ID)
			continue
		}
		kept = append(kept, rec)
	}
	return kept, removed
}
