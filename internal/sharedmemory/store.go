package sharedmemory

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/knowledge"
	"github.com/ridhomujizat/lana-harness/internal/secretlike"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
	"gopkg.in/yaml.v3"
)

const maxBytes = 128 << 10

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,119}$`)
var errConflict = errors.New("revision conflict, read the note again before editing")
var errDuplicate = errors.New("duplicate note")
var errSecret = errors.New("refused possible credential")

type ReadInput struct {
	Query  string `json:"query,omitempty"`
	ID     string `json:"id,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Status bool   `json:"status,omitempty"`
}
type WriteInput struct {
	ID          string   `json:"id"`
	Revision    string   `json:"revision,omitempty"`
	Description string   `json:"description,omitempty"`
	Body        *string  `json:"body,omitempty"`
	Aliases     []string `json:"aliases,omitempty"`
	Expires     *string  `json:"expires,omitempty"`
	Archive     bool     `json:"archive,omitempty"`
}
type header struct {
	Description string   `yaml:"description"`
	Aliases     []string `yaml:"aliases,omitempty"`
	Source      string   `yaml:"source"`
	Updated     string   `yaml:"updated"`
	Expires     string   `yaml:"expires,omitempty"`
}

func readRegular(path string, limit int) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > int64(limit) {
		return nil, errors.New("expected a regular file within the size limit")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > limit || !utf8.Valid(b) {
		return nil, errors.New("invalid note")
	}
	return b, nil
}

func noteID(s string) (string, error) {
	id := strings.TrimSuffix(s, ".md")
	if !validID.MatchString(id) || id == "memory" {
		return "", errors.New("invalid note id, use lowercase letters, digits, _ or -")
	}
	return id, nil
}

func revision(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data))[:24] }

func active(expires string) bool {
	if expires == "" {
		return true
	}
	d, err := time.Parse(time.DateOnly, expires)
	return err == nil && time.Now().UTC().Before(d)
}

func (c Client) Read(in ReadInput) (string, error) {
	p, err := c.Resolve()
	if err != nil {
		return "", err
	}
	if in.Status {
		if in.ID != "" || in.Query != "" || in.Offset != 0 {
			return "", errors.New("status takes no other field")
		}
		lines, err := StatusLines(c.Home, p.ID)
		if err != nil {
			return "", err
		}
		if len(lines) == 0 {
			return "No linked laptops. These notes are only on this laptop.", nil
		}
		return strings.Join(lines, "\n"), nil
	}
	if in.ID == "" {
		if strings.TrimSpace(in.Query) == "" || in.Offset != 0 {
			return "", errors.New("provide a query or id")
		}
		notes, err := Load(p.Directory)
		if err != nil {
			return "", err
		}
		text := Render(Rank(in.Query, notes))
		if text == "" {
			text = "No matching notes."
		}
		return text + staleNote(c.Home, p.ID), nil
	}
	if in.Query != "" || in.Offset < 0 {
		return "", errors.New("provide one id and a nonnegative offset")
	}
	name, rev, other := strings.Cut(in.ID, "@")
	id, err := noteID(name)
	if err != nil {
		return "", err
	}
	var data []byte
	if other {
		text, err := otherVersion(c.Home, p.ID, id, rev)
		if err != nil {
			return "", err
		}
		data = []byte(text)
	} else if data, err = readRegular(filepath.Join(p.Directory, id+".md"), maxBytes); err != nil {
		return "", errors.New("note unavailable")
	}
	if secretlike.Match(string(data)) {
		return "", errSecret
	}
	runes := []rune(string(data))
	if in.Offset > len(runes) {
		return "", errors.New("offset past end of note")
	}
	end := min(len(runes), in.Offset+4000)
	tail := ""
	if end < len(runes) {
		tail = fmt.Sprintf("\n[next offset %d]", end)
	}
	if other {
		return fmt.Sprintf("%s other version %s, not editable\n%s%s", id, rev, string(runes[in.Offset:end]), tail), nil
	}
	tail += conflictNote(c.Home, p.ID, id) + staleNote(c.Home, p.ID)
	return fmt.Sprintf("%s revision %s\n%s%s", id, revision(data), string(runes[in.Offset:end]), tail), nil
}

func (c Client) Write(in WriteInput) (string, error) {
	unlock, err := lock(c.Home)
	if err != nil {
		return "", err
	}
	defer unlock()
	p, err := c.Resolve()
	if err != nil {
		return "", err
	}
	if !p.CanWrite(c.Reader) {
		return "", errors.New("read-only shared memory")
	}
	id, err := noteID(in.ID)
	if err != nil {
		return "", err
	}
	path := filepath.Join(p.Directory, id+".md")
	data, err := readRegular(path, maxBytes)
	exists := err == nil
	if !exists && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if exists && revision(data) != in.Revision || !exists && in.Revision != "" {
		return "", errConflict
	}
	if in.Archive {
		if !exists || in.Description != "" || in.Body != nil || in.Aliases != nil || in.Expires != nil {
			return "", errors.New("archive requires only an existing id and revision")
		}
		dir := filepath.Join(p.Directory, ".archive")
		if err := os.MkdirAll(dir, 0700); err != nil {
			return "", err
		}
		if err := os.Rename(path, filepath.Join(dir, id+".md")); err != nil {
			return "", err
		}
		return "Archived " + id, nil
	}
	meta := header{}
	body := ""
	if exists {
		page := knowledge.ParsePage(id, string(data))
		if page.Meta.Description == "" {
			return "", errors.New("repair invalid note header before updating")
		}
		meta.Description = page.Meta.Description
		meta.Aliases = page.Meta.Aliases
		meta.Expires = expiry(page.Meta)
		body = page.Body
	}
	if in.Description != "" {
		meta.Description = in.Description
	}
	if in.Body != nil {
		body = *in.Body
	}
	if in.Aliases != nil {
		meta.Aliases = in.Aliases
	}
	if in.Expires != nil {
		meta.Expires = *in.Expires
	}
	if !active(meta.Expires) {
		return "", errors.New("expires must be a future UTC date (YYYY-MM-DD) or empty")
	}
	catalog, err := catalogForWrite(p.Directory)
	if err != nil {
		return "", err
	}
	return catalog.save(id, c.Reader, meta, body, exists)
}

type catalog struct {
	dir       string
	count     int
	bySummary map[string]string
}

func normalize(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func catalogForWrite(dir string) (*catalog, error) {
	notes, err := load(dir, true)
	if err != nil {
		return nil, err
	}
	c := &catalog{dir: dir, bySummary: map[string]string{}}
	for _, n := range notes {
		c.bySummary[normalize(n.Description)] = strings.TrimSuffix(n.Name, ".md")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, f := range entries {
		if isNote(f) {
			c.count++
		}
	}
	return c, nil
}

// save is called under the shared lock. Imports only create, never replace.
func (c *catalog) save(id, source string, h header, body string, exists bool) (string, error) {
	data, err := c.render(id, source, h, body, exists)
	if err != nil {
		return "", err
	}
	if err := webfiles.AtomicWriteMode(filepath.Join(c.dir, id+".md"), data, 0600); err != nil {
		return "", err
	}
	c.bySummary[normalize(h.Description)] = id
	if !exists {
		c.count++
	}
	return id + " revision " + revision(data), nil
}

// render checks a note and returns the text of its file.
func (c *catalog) render(id, source string, h header, body string, exists bool) ([]byte, error) {
	if !exists {
		for _, dir := range []string{c.dir, filepath.Join(c.dir, ".archive")} {
			if _, err := os.Lstat(filepath.Join(dir, id+".md")); err == nil {
				return nil, errDuplicate
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
		if c.count >= maxFiles {
			return nil, errors.New("catalog full, archive old notes first")
		}
	}
	h.Description = strings.Join(strings.Fields(h.Description), " ")
	if h.Description == "" || utf8.RuneCountInString(h.Description) > 1024 {
		return nil, errors.New("provide a description of 1 to 1024 characters")
	}
	key := normalize(h.Description)
	if other, ok := c.bySummary[key]; ok && other != id {
		return nil, fmt.Errorf("%w: %s", errDuplicate, other)
	}
	h.Updated = time.Now().UTC().Format(time.RFC3339Nano)
	h.Source = source
	front, err := yaml.Marshal(h)
	if err != nil {
		return nil, err
	}
	if len(front)+8 > maxHeader {
		return nil, errors.New("note header too large")
	}
	data := []byte("---\n" + string(front) + "---\n\n" + body)
	if len(data) > maxBytes {
		return nil, errors.New("note exceeds 128 KiB")
	}
	if secretlike.Match(string(data)) {
		return nil, errSecret
	}
	return data, nil
}

type ImportResult struct{ Imported, Duplicate, Invalid, Sensitive int }

// Import normalizes Claude notes to portable Markdown. Private metadata and
// the source index are deliberately omitted. Re-running cannot resurrect an
// archived id or overwrite a change from another client.
func (c Client) Import(dir string) (ImportResult, error) {
	var result ImportResult
	if c.Reader != Owner {
		return result, ErrUnbound
	}
	unlock, err := lock(c.Home)
	if err != nil {
		return result, err
	}
	defer unlock()
	p, err := c.Resolve()
	if err != nil {
		return result, err
	}
	if !p.CanWrite(c.Reader) {
		return result, ErrUnbound
	}
	catalog, err := catalogForImport(p.Directory)
	if err != nil {
		return result, err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return result, err
	}
	for _, f := range files {
		if !isNote(f) {
			continue
		}
		id, h, body, err := parseSourceNote(dir, f.Name())
		if err != nil {
			result.Invalid++
			continue
		}
		_, err = catalog.save(id, "import", h, body, false)
		switch {
		case err == nil:
			result.Imported++
		case errors.Is(err, errDuplicate):
			result.Duplicate++
		case errors.Is(err, errSecret):
			result.Sensitive++
		default:
			return result, err
		}
	}
	return result, nil
}

// parseSourceNote reads one source note without changing its folder.
func parseSourceNote(dir, name string) (string, header, string, error) {
	id, err := noteID(name)
	if err != nil {
		return "", header{}, "", err
	}
	data, err := readRegular(filepath.Join(dir, name), maxBytes)
	if err != nil {
		return "", header{}, "", err
	}
	raw := strings.ReplaceAll(string(data), "\r\n", "\n")
	_, body, ok := strings.Cut(raw, "\n---\n")
	if !ok || !strings.HasPrefix(raw, "---\n") {
		return "", header{}, "", errors.New("missing note frontmatter")
	}
	n := parseNote(name, raw)
	if n.Description == "" || utf8.RuneCountInString(n.Description) > 1024 {
		return "", header{}, "", errors.New("provide a description of 1 to 1024 characters")
	}
	h := header{Description: n.Description, Aliases: n.aliases, Expires: n.expires}
	return id, h, strings.TrimPrefix(body, "\n"), nil
}

// catalogForImport includes archived descriptions, so imports and sync skip
// duplicates of archived notes.
func catalogForImport(dir string) (*catalog, error) {
	catalog, err := catalogForWrite(dir)
	if err != nil {
		return nil, err
	}
	archived, err := load(filepath.Join(dir, ".archive"), true)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, n := range archived {
		catalog.bySummary[normalize(n.Description)] = strings.TrimSuffix(n.Name, ".md")
	}
	return catalog, nil
}
