package sharedmemory

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/knowledge"
	"github.com/ridhomujizat/lana-harness/internal/secretlike"
)

// OwnerProject is the local dashboard's view of a managed project. External
// catalogs, workspace paths and global preferences stay outside this API.
type OwnerProject struct {
	ID      string   `json:"id"`
	Readers []string `json:"readers"`
	Writers []string `json:"writers"`
}

func OwnerProjects(home string) ([]OwnerProject, error) {
	ps, err := projects(home)
	if err != nil {
		return nil, err
	}
	out := []OwnerProject{}
	for _, p := range ps {
		if agenthome.ValidName(p.ID) && len(p.Workspaces) > 0 {
			out = append(out, OwnerProject{p.ID, append([]string{}, p.Readers...), append([]string{}, p.Writers...)})
		}
	}
	return out, nil
}

func ownerRoot(home, project string) (*os.Root, error) {
	ps, err := OwnerProjects(home)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(ps, func(p OwnerProject) bool { return p.ID == project }) {
		return nil, ErrUnbound
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil, err
	}
	for _, part := range []string{"shared-memory", project} {
		st, err := root.Lstat(part)
		if err != nil || !st.IsDir() {
			_ = root.Close()
			return nil, fs.ErrNotExist
		}
		child, err := root.OpenRoot(part)
		_ = root.Close()
		if err != nil {
			return nil, err
		}
		root = child
	}
	return root, nil
}

type OwnerNote struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Updated     string `json:"updated"`
	Expires     string `json:"expires,omitempty"`
	Active      bool   `json:"active"`
	Revision    string `json:"revision"`
	Body        string `json:"body,omitempty"`
	Preview     string `json:"preview,omitempty"`
}

func readOwnerNote(root *os.Root, id string) (OwnerNote, error) {
	var n OwnerNote
	if clean, err := noteID(id); err != nil || clean != id {
		return n, fs.ErrNotExist
	}
	name := id + ".md"
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxBytes {
		return n, fs.ErrNotExist
	}
	f, err := root.Open(name)
	if err != nil {
		return n, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(data) > maxBytes || !utf8.Valid(data) || secretlike.Match(name+" "+string(data)) {
		return n, fs.ErrNotExist
	}
	page := knowledge.ParsePage(name, string(data))
	desc := strings.Join(strings.Fields(page.Meta.Description), " ")
	if desc == "" || len(data)-len(page.Body) > maxHeader+1 {
		return n, fs.ErrNotExist
	}
	source, _ := page.Meta.Extra["source"].(string)
	expires := expiry(page.Meta)
	return OwnerNote{ID: id, Source: source, Description: desc, Updated: page.Meta.Updated,
		Expires: expires, Active: active(expires), Revision: revision(data), Body: page.Body}, nil
}

// OwnerNotes searches one bounded catalog on demand. Never load the catalog
// for a prompt or send all note bodies to a browser.
func OwnerNotes(ctx context.Context, home, project, query string) ([]OwnerNote, error) {
	root, err := ownerRoot(home, project)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	out := []OwnerNote{}
	q := strings.ToLower(strings.TrimSpace(query))
	title := strings.NewReplacer("-", " ", "_", " ")
	scanned := 0
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !isNote(entry) {
			continue
		}
		scanned++
		if scanned > maxFiles {
			break
		}
		n, err := readOwnerNote(root, strings.TrimSuffix(entry.Name(), ".md"))
		if err != nil {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(n.ID+" "+title.Replace(n.ID)+" "+n.Description+" "+n.Body), q) {
			continue
		}
		n.Body = ""
		out = append(out, n)
	}
	slices.SortStableFunc(out, func(a, b OwnerNote) int { return strings.Compare(b.Updated, a.Updated) })
	return out, nil
}

// ReadAnyNote reads a note, or the archived one with this id.
func ReadAnyNote(home, project, id string) (n OwnerNote, archived bool, err error) {
	root, err := ownerRoot(home, project)
	if err != nil {
		return OwnerNote{}, false, err
	}
	defer func() { _ = root.Close() }()
	if n, err = readOwnerNote(root, id); !errors.Is(err, fs.ErrNotExist) {
		return n, false, err
	}
	old, err := root.OpenRoot(".archive")
	if err != nil {
		return OwnerNote{}, false, err
	}
	defer func() { _ = old.Close() }()
	n, err = readOwnerNote(old, id)
	return n, err == nil, err
}

func ReadOwnerNote(home, project, id string) (OwnerNote, error) {
	root, err := ownerRoot(home, project)
	if err != nil {
		return OwnerNote{}, err
	}
	defer func() { _ = root.Close() }()
	n, err := readOwnerNote(root, id)
	if err == nil && n.Active {
		n.Preview = Render([]Note{{Name: n.ID + ".md", Description: n.Description}})
	}
	return n, err
}

// WikiSource includes only reviewed note fields. The deterministic bytes
// let SaveSource deduplicate retries and retain distinct revisions.
func (n OwnerNote) WikiSource(project string) (string, []byte) {
	title := fmt.Sprintf("Memory %s %.8s %s", project, n.Revision, n.ID)
	text := fmt.Sprintf("# %s\n\nProject: %s\nNote: %s.md\nRevision: %s\nLast writer: %s\nUpdated: %s\n", n.ID, project, n.ID, n.Revision, n.Source, n.Updated)
	if n.Expires != "" {
		text += "Expires: " + n.Expires + " UTC\n"
	}
	return title, []byte(text + "\n" + n.Description + "\n\n" + n.Body)
}
