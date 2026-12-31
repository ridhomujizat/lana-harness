package cmdchat

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// projectDirName is the folder Command Code keeps its session transcripts in
// under the owner's home.
const projectDirName = ".commandcode"

// idPattern is a canonical UUID: 8-4-4-4-12 hex digits, case-insensitive.
var idPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ValidID reports whether id may name a Command Code conversation.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// Found is the conversation located for a folder and start time.
type Found struct {
	ID      string
	Path    string
	Cwd     string
	Started time.Time
}

// header is the first line of a Command Code transcript.
type header struct {
	Type      string `json:"type"`
	Version   int    `json:"version"`
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Cwd       string `json:"cwd"`
}

const headerMax = 64 << 10

// TranscriptInfo reads the session header of path and reports whether path is
// a Command Code transcript of a known session.
func TranscriptInfo(path string) (Found, bool) {
	base := filepath.Base(path)
	if !strings.HasSuffix(base, ".jsonl") {
		return Found{}, false
	}
	id := strings.TrimSuffix(base, ".jsonl")
	if !ValidID(id) {
		return Found{}, false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return Found{}, false
	}
	hdr, ok := readHeader(path)
	if !ok {
		return Found{}, false
	}
	if hdr.ID == "" {
		hdr.ID = id
	}
	return Found{ID: hdr.ID, Path: path, Cwd: hdr.Cwd, Started: hdr.Started}, true
}

type parsedHeader struct {
	ID      string
	Cwd     string
	Started time.Time
}

// readHeader reads the "session" line of a transcript, looking only at the
// first few lines and bounded bytes. A missing or garbled header is not fatal.
func readHeader(path string) (parsedHeader, bool) {
	f, err := os.Open(path)
	if err != nil {
		return parsedHeader{}, false
	}
	defer func() { _ = f.Close() }()
	reader := bufio.NewReaderSize(f, 8*1024)
	var read int
	for i := 0; i < 5 && read < headerMax; i++ {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			read += len(line)
			trimmed := bytes.TrimSpace(line)
			var h header
			if json.Unmarshal(trimmed, &h) == nil && h.Type == "session" {
				out := parsedHeader{ID: h.ID, Cwd: h.Cwd}
				if h.Timestamp != "" {
					if at, perr := time.Parse(time.RFC3339Nano, h.Timestamp); perr == nil {
						out.Started = at
					}
				}
				return out, true
			}
		}
		if err != nil {
			break
		}
	}
	return parsedHeader{}, false
}

// ProjectsRoot returns the folder Command Code stores project session folders
// under: <home>/.commandcode/projects, or "" when home is empty.
func ProjectsRoot(home string) string {
	if home == "" {
		return ""
	}
	return filepath.Join(home, projectDirName, "projects")
}

// TranscriptPath returns the transcript path of conversation id in the project
// folder of cwd. It returns "" when any part is missing or invalid.
func TranscriptPath(home, cwd, id string) string {
	if home == "" || cwd == "" || !ValidID(id) {
		return ""
	}
	return filepath.Join(ProjectsRoot(home), Slug(cwd), id+".jsonl")
}

// FindByID finds the transcript of a known conversation id for cwd. When the
// folder slug does not name the folder on disk it looks across all project
// folders, since the id is unique.
func FindByID(home, cwd, id string) (Found, bool) {
	if home == "" || !ValidID(id) {
		return Found{}, false
	}
	if cwd != "" {
		path := TranscriptPath(home, cwd, id)
		if found, ok := TranscriptInfo(path); ok {
			if found.Cwd == "" {
				found.Cwd = cwd
			}
			return found, true
		}
	}
	matches, err := filepath.Glob(filepath.Join(home, projectDirName, "projects", "*", id+".jsonl"))
	if err != nil {
		return Found{}, false
	}
	for _, path := range matches {
		if found, ok := TranscriptInfo(path); ok {
			return found, true
		}
	}
	return Found{}, false
}

// FindTranscript finds the newest Command Code conversation of cwd modified at
// or after since, found by folder and start time. A folder whose slug does not
// resolve on disk is searched across all project folders by the header cwd.
func FindTranscript(home, cwd string, since time.Time) (Found, bool) {
	if home == "" || cwd == "" {
		return Found{}, false
	}
	projects := filepath.Join(home, projectDirName, "projects")
	dir := filepath.Join(projects, Slug(cwd))
	if found, ok := findInDir(dir, cwd, since); ok {
		return found, true
	}
	entries, err := os.ReadDir(projects)
	if err != nil {
		return Found{}, false
	}
	wantDir := filepath.Clean(dir)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		sub := filepath.Join(projects, entry.Name())
		if filepath.Clean(sub) == wantDir {
			continue
		}
		if found, ok := findInDir(sub, cwd, since); ok {
			return found, true
		}
	}
	return Found{}, false
}

// findInDir finds the newest matching transcript in one project folder.
func findInDir(dir, cwd string, since time.Time) (Found, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return Found{}, false
	}
	want := physicalPath(cwd)
	var (
		best        Found
		bestMod     time.Time
		bestStarted time.Time
		found       bool
	)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		id := strings.TrimSuffix(name, ".jsonl")
		if !ValidID(id) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if !since.IsZero() && info.ModTime().Before(since) {
			continue
		}
		path := filepath.Join(dir, name)
		hdr, ok := readHeader(path)
		if !ok || hdr.Cwd == "" || !samePath(hdr.Cwd, want) {
			continue
		}
		if hdr.ID == "" {
			hdr.ID = id
		}
		mod := info.ModTime()
		if found && (mod.Before(bestMod) || (mod.Equal(bestMod) && !hdr.Started.After(bestStarted))) {
			continue
		}
		best = Found{ID: hdr.ID, Path: path, Cwd: hdr.Cwd, Started: hdr.Started}
		bestMod = mod
		bestStarted = hdr.Started
		found = true
	}
	return best, found
}

// physicalPath resolves symlinks when the path exists, else returns the cleaned
// path.
func physicalPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

// samePath reports whether two paths name the same directory, comparing cleaned
// paths and then their symlink-resolved forms.
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(ca); err == nil {
		ca = resolved
	}
	if resolved, err := filepath.EvalSymlinks(cb); err == nil {
		cb = resolved
	}
	return ca == cb
}

// Slug is Command Code's project folder name for cwd: the @sindresorhus/slugify
// encoding it uses (transliterate, decamelize, lowercase, non-alphanumeric runs
// to "-"), falling back to "root" when nothing alphanumeric remains (such as "/").
func Slug(dir string) string {
	if dir == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	s := transliteratePath(dir)
	s = decamelize(s)
	s = strings.ToLower(s)
	s = possessiveRE.ReplaceAllString(s, "$1$2$3")
	var b strings.Builder
	sep := false
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if sep && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			sep = false
			continue
		}
		sep = true
	}
	if b.Len() == 0 {
		return "root"
	}
	return b.String()
}

// LaunchLine builds the shell command line that starts Command Code in an
// assigned worktree with its onboarding and auto-update prompts off. Every flag
// value is single-quoted for a POSIX shell; an unknown permission value is
// omitted rather than guessed.
func LaunchLine(model, permission string) string {
	parts := []string{"cmd", "--trust", "--skip-onboarding", "--no-auto-update"}
	if m := strings.TrimSpace(model); m != "" {
		parts = append(parts, "-m", shellQuote(m))
	}
	if mode, ok := CLIMode(permission); ok && strings.TrimSpace(permission) != "" {
		parts = append(parts, "--permission-mode", shellQuote(mode))
	}
	return strings.Join(parts, " ")
}

// ResumeLine builds the shell command line that resumes a Command Code
// conversation in place: --resume <id> when id is a valid UUID, else --continue.
func ResumeLine(id, model, permission string) string {
	line := LaunchLine(model, permission)
	if ValidID(id) {
		return line + " --resume " + shellQuote(id)
	}
	return line + " --continue"
}

// shellQuote single-quotes s for a POSIX shell, escaping embedded single quotes.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var (
	decamelRe1   = regexp.MustCompile(`([A-Z]{2,})(\d+)`)
	decamelRe2   = regexp.MustCompile(`([a-z\d]+)([A-Z]{2,})`)
	decamelRe3   = regexp.MustCompile(`([a-z\d])([A-Z])`)
	decamelRe4   = regexp.MustCompile(`([A-Z]+)([A-Z][a-rt-z\d]+)`)
	possessiveRE = regexp.MustCompile(`([a-zA-Z\d]+)'([ts])(\s|$)`)
)

// decamelize separates capitalized words like the slugify package does.
func decamelize(s string) string {
	s = decamelRe1.ReplaceAllString(s, "$1 $2")
	s = decamelRe2.ReplaceAllString(s, "$1 $2")
	s = decamelRe3.ReplaceAllString(s, "$1 $2")
	s = decamelRe4.ReplaceAllString(s, "$1 $2")
	return s
}

// specialReplacements are slugify's own symbol replacements.
var specialReplacements = []struct{ old, new string }{
	{"&", " and "},
	{"♥", " love "},
	{"🦄", " unicorn "},
}

// latinReplacements covers the common non-decomposing Latin letters (German
// umlauts and the like) that slugify's transliteration expands to ASCII text.
var latinReplacements = map[rune]string{
	'ä': "ae", 'Ä': "AE", 'ö': "oe", 'Ö': "OE", 'ü': "ue", 'Ü': "UE",
	'ß': "ss", 'ẞ': "SS",
	'æ': "ae", 'Æ': "AE", 'œ': "oe", 'Œ': "OE",
	'ø': "o", 'Ø': "O", 'đ': "d", 'Đ': "D", 'ð': "d", 'Ð': "D",
	'þ': "th", 'Þ': "TH", 'ł': "l", 'Ł': "L", 'ı': "i", 'İ': "I",
	'å': "a", 'Å': "A",
}

// transliteratePath turns non-ASCII text into ASCII the way slugify's
// transliteration does for the common Latin letters, and drops combining marks.
func transliteratePath(s string) string {
	for _, repl := range specialReplacements {
		s = strings.ReplaceAll(s, repl.old, repl.new)
	}
	var b strings.Builder
	for _, r := range s {
		if r < 0x80 {
			b.WriteRune(r)
			continue
		}
		if repl, ok := latinReplacements[r]; ok {
			b.WriteString(repl)
			continue
		}
		if unicode.IsMark(r) {
			continue
		}
		// Decompose accented Latin letters (é, ñ, ç, …) and keep the base.
		decomposed := norm.NFD.String(string(r))
		wrote := false
		for _, dr := range decomposed {
			if unicode.IsMark(dr) {
				continue
			}
			if dr < 0x80 {
				b.WriteRune(dr)
				wrote = true
			}
		}
		if wrote {
			continue
		}
		// A character slugify has no ASCII form for becomes a separator.
		b.WriteByte('-')
	}
	return b.String()
}
