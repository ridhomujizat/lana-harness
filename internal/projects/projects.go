// Package projects stores the owner's projects: a folder of work with its own
// chats, instructions and agents. Each project is one project.json under
// <home>/projects/<id>/; Lana's own data for the project lives in that same
// directory, and linking a folder never writes into the folder.
package projects

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	defaultIcon   = "folder"
	defaultColor  = "gray"
	sourceFolder  = "folder"
	sourceLana    = "lana"
	maxNameRunes  = 80
	maxSlugLength = 48
	slugFallback  = "project"
)

// Instructions is where a project's instructions come from.
type Instructions struct {
	Source string `json:"source"`          // "folder" (default) | "lana"
	Text   string `json:"text,omitempty"`  // used when Source == "lana"
	Notes  string `json:"notes,omitempty"` // added for both sources
}

// Project is one project of the owner.
type Project struct {
	ID                  string       `json:"id"`
	Name                string       `json:"name"`
	Description         string       `json:"description,omitempty"`
	Icon                string       `json:"icon"`   // lucide name, default "folder"
	Color               string       `json:"color"`  // gray|blue|green|violet|red|amber|teal|rose
	Folder              string       `json:"folder"` // absolute, cleaned, symlinks resolved
	Linked              bool         `json:"linked"` // true = existing folder linked
	Lead                string       `json:"lead"`
	Members             []string     `json:"members"` // excludes the lead, no duplicates
	Groups              []string     `json:"groups"`  // team names (wave 2), may be empty
	Instructions        Instructions `json:"instructions"`
	AttachmentsInFolder bool         `json:"attachments_in_folder"`
	Pinned              bool         `json:"pinned"`
	ArchivedAt          int64        `json:"archived_at,omitempty"` // unix seconds, 0 = active
	CreatedAt           int64        `json:"created_at"`
	UpdatedAt           int64        `json:"updated_at"`
}

// Agents returns the lead then the members.
func (p Project) Agents() []string {
	out := make([]string, 0, len(p.Members)+1)
	if p.Lead != "" {
		out = append(out, p.Lead)
	}
	return append(out, p.Members...)
}

// HasAgent reports whether name is the lead or a member.
func (p Project) HasAgent(name string) bool {
	if name == "" {
		return false
	}
	if name == p.Lead {
		return true
	}
	for _, m := range p.Members {
		if m == name {
			return true
		}
	}
	return false
}

// Errors returned by Store and Validate.
var (
	ErrNotFound    = errors.New("project not found")
	ErrFolderTaken = errors.New("project folder taken")
	ErrInvalid     = errors.New("invalid project")
)

// Known icon names and colors a project may use.
var knownIcons = map[string]bool{
	"folder": true, "rocket": true, "globe": true, "book-open": true,
	"heart": true, "briefcase": true, "languages": true, "palette": true,
	"code-xml": true, "pen-tool": true, "camera": true, "coffee": true,
	"plane": true, "leaf": true, "gem": true, "star": true,
}

// IconPrefix marks an icon field that names an uploaded picture (spec 100):
// "img:<id>", served by GET /v1/icons/{id}.
const IconPrefix = "img:"

var iconIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ValidIconID reports whether id has the shape of an uploaded picture's id.
func ValidIconID(id string) bool { return iconIDPattern.MatchString(id) }

func validIcon(icon string) bool {
	if id, ok := strings.CutPrefix(icon, IconPrefix); ok {
		return ValidIconID(id)
	}
	return knownIcons[icon]
}

var knownColors = map[string]bool{
	"gray": true, "blue": true, "green": true, "violet": true,
	"red": true, "amber": true, "teal": true, "rose": true,
}

// latinFold maps accented lower-case Latin letters to their bare form. A
// value may be more than one letter (for example ß -> ss).
var latinFold = map[rune]string{
	'à': "a", 'á': "a", 'â': "a", 'ã': "a", 'ä': "a", 'å': "a", 'ā': "a", 'ă': "a", 'ą': "a",
	'æ': "ae",
	'ç': "c", 'ć': "c", 'ĉ': "c", 'ċ': "c", 'č': "c",
	'ď': "d", 'đ': "d", 'ð': "d",
	'è': "e", 'é': "e", 'ê': "e", 'ë': "e", 'ē': "e", 'ĕ': "e", 'ė': "e", 'ę': "e", 'ě': "e",
	'ğ': "g", 'ĝ': "g", 'ġ': "g", 'ģ': "g",
	'ĥ': "h", 'ħ': "h",
	'ì': "i", 'í': "i", 'î': "i", 'ï': "i", 'ĩ': "i", 'ī': "i", 'ĭ': "i", 'į': "i", 'ǐ': "i",
	'ĵ': "j",
	'ķ': "k",
	'ĺ': "l", 'ļ': "l", 'ľ': "l", 'ł': "l",
	'ñ': "n", 'ń': "n", 'ņ': "n", 'ň': "n",
	'ò': "o", 'ó': "o", 'ô': "o", 'õ': "o", 'ö': "o", 'ø': "o", 'ō': "o", 'ŏ': "o", 'ő': "o",
	'œ': "oe",
	'ŕ': "r", 'ŗ': "r", 'ř': "r",
	'ś': "s", 'ŝ': "s", 'ş': "s", 'š': "s", 'ß': "ss",
	'ţ': "t", 'ť': "t", 'ŧ': "t",
	'ù': "u", 'ú': "u", 'û': "u", 'ü': "u", 'ũ': "u", 'ū': "u", 'ŭ': "u", 'ů': "u", 'ű': "u", 'ų': "u",
	'ŵ': "w",
	'ý': "y", 'ÿ': "y", 'ŷ': "y",
	'ź': "z", 'ż': "z", 'ž': "z",
	'þ': "th",
}

// Slug turns a project name into a file-name-safe id: lower-case ASCII letters
// and digits kept, other runs replaced by a single '-', trimmed, at most 48
// characters, and "project" when nothing remains.
func Slug(name string) string {
	var b strings.Builder
	pendingDash := false
	write := func(s string) {
		if pendingDash && b.Len() > 0 {
			b.WriteByte('-')
		}
		pendingDash = false
		b.WriteString(s)
	}
	for _, r := range strings.ToLower(name) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			write(string(r))
		default:
			if folded, ok := latinFold[r]; ok {
				write(folded)
			} else {
				pendingDash = true
			}
		}
	}
	out := b.String()
	if len(out) > maxSlugLength {
		out = out[:maxSlugLength]
	}
	out = strings.Trim(out, "-")
	if out == "" {
		return slugFallback
	}
	return out
}

// Validate checks the fields a project must have before it is stored.
func Validate(p Project) error {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return fmt.Errorf("%w: name is required", ErrInvalid)
	}
	if utf8.RuneCountInString(name) > maxNameRunes {
		return fmt.Errorf("%w: name is longer than %d characters", ErrInvalid, maxNameRunes)
	}
	if !validIcon(p.Icon) {
		return fmt.Errorf("%w: unknown icon %q", ErrInvalid, p.Icon)
	}
	if !knownColors[p.Color] {
		return fmt.Errorf("%w: unknown color %q", ErrInvalid, p.Color)
	}
	if p.Folder == "" || !filepath.IsAbs(p.Folder) {
		return fmt.Errorf("%w: folder must be an absolute path", ErrInvalid)
	}
	switch p.Instructions.Source {
	case sourceFolder, sourceLana:
	default:
		return fmt.Errorf("%w: unknown instructions source %q", ErrInvalid, p.Instructions.Source)
	}
	return nil
}

// AttachRoot is where a project's chat attachments live (attach.Dir under it).
func AttachRoot(s *Store, p Project) string {
	if p.AttachmentsInFolder {
		return p.Folder
	}
	return s.Dir(p.ID)
}

// cleanFolder makes folder absolute and clean, resolving symlinks when the
// path exists.
func cleanFolder(folder string) string {
	if folder == "" {
		return ""
	}
	abs, err := filepath.Abs(folder)
	if err != nil {
		abs = filepath.Clean(folder)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return abs
}

// applyDefaults fills the fields that have defaults when a project is created.
func applyDefaults(p *Project) {
	if p.Icon == "" {
		p.Icon = defaultIcon
	}
	if p.Color == "" {
		p.Color = defaultColor
	}
	if p.Instructions.Source == "" {
		p.Instructions.Source = sourceFolder
	}
}

// normalizeMembers drops the lead, empty names and duplicates from Members,
// keeping order, and makes Members and Groups non-nil.
func normalizeMembers(p *Project) {
	seen := make(map[string]bool, len(p.Members)+1)
	if p.Lead != "" {
		seen[p.Lead] = true
	}
	out := make([]string, 0, len(p.Members))
	for _, m := range p.Members {
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	p.Members = out
	if p.Groups == nil {
		p.Groups = []string{}
	}
}
