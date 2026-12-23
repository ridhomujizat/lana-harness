package sharedmemory

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/knowledge"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
	"gopkg.in/yaml.v3"
)

type SyncResult struct{ Imported, Updated, Unchanged, Kept, Invalid, Sensitive int }

// Sync refreshes imported notes from each project's source folders. Source
// folders are read only and edits from another client are never overwritten.
func Sync(ctx context.Context, home string) (SyncResult, error) {
	var result SyncResult
	if !filepath.IsAbs(home) {
		return result, ErrUnbound
	}
	ps, err := projects(home)
	if err != nil {
		return result, err
	}
	var errs []error
	for _, p := range ps {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if len(p.Imports) == 0 {
			continue
		}
		if p.ID != "" {
			if !agenthome.ValidName(p.ID) {
				continue
			}
			p.Directory = filepath.Join(home, "shared-memory", p.ID)
		}
		if !filepath.IsAbs(p.Directory) {
			continue
		}
		if err := syncProject(ctx, home, p, &result, &errs); err != nil {
			return result, err
		}
	}
	return result, errors.Join(errs...)
}

func syncProject(ctx context.Context, home string, p Project, result *SyncResult, errs *[]error) error {
	unlock, err := lock(home)
	if err != nil {
		*errs = append(*errs, err)
		return nil
	}
	defer unlock()
	catalog, err := catalogForImport(p.Directory)
	if err != nil {
		*errs = append(*errs, err)
		return nil
	}
	claimed := map[string]bool{}
	for _, dir := range p.Imports {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !filepath.IsAbs(dir) {
			continue
		}
		st, err := os.Stat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			*errs = append(*errs, err)
			continue
		}
		if !st.IsDir() {
			continue
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			*errs = append(*errs, err)
			continue
		}
		for _, f := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !isNote(f) {
				continue
			}
			id, err := noteID(f.Name())
			if err != nil {
				result.Invalid++
				continue
			}
			if claimed[id] {
				result.Kept++
				continue
			}
			claimed[id] = true
			syncNote(dir, f.Name(), id, catalog, result)
		}
	}
	return nil
}

func syncNote(dir, name, id string, catalog *catalog, result *SyncResult) {
	_, h, body, err := parseSourceNote(dir, name)
	if err != nil {
		result.Invalid++
		return
	}
	data, err := readRegular(filepath.Join(catalog.dir, id+".md"), maxBytes)
	if err == nil {
		ch, catalogBody, err := parseCatalogNote(id+".md", data)
		if err != nil || ch.Source != "import" {
			result.Kept++
			return
		}
		desc := strings.Join(strings.Fields(h.Description), " ")
		catalogDesc := strings.Join(strings.Fields(ch.Description), " ")
		if desc == catalogDesc && h.Expires == ch.Expires && body == catalogBody {
			result.Unchanged++
			return
		}
		nh := header{Description: desc, Aliases: mergeAliases(ch.Aliases, h.Aliases), Expires: h.Expires}
		oldKey := normalize(ch.Description)
		deleted := false
		if desc != catalogDesc && catalog.bySummary[oldKey] == id {
			delete(catalog.bySummary, oldKey)
			deleted = true
		}
		_, err = catalog.save(id, "import", nh, body, true)
		if err != nil && deleted {
			catalog.bySummary[oldKey] = id
		}
		switch {
		case err == nil:
			result.Updated++
		case errors.Is(err, errDuplicate):
			result.Kept++
		case errors.Is(err, errSecret):
			result.Sensitive++
		default:
			result.Invalid++
		}
		return
	}
	if !errors.Is(err, os.ErrNotExist) {
		result.Kept++
		return
	}
	if _, err := os.Lstat(filepath.Join(catalog.dir, ".archive", id+".md")); err == nil {
		result.Kept++
		return
	}
	nh := header{Description: h.Description, Aliases: h.Aliases, Expires: h.Expires}
	_, err = catalog.save(id, "import", nh, body, false)
	switch {
	case err == nil:
		result.Imported++
	case errors.Is(err, errDuplicate):
		result.Kept++
	case errors.Is(err, errSecret):
		result.Sensitive++
	default:
		result.Invalid++
	}
}

func parseCatalogNote(name string, data []byte) (header, string, error) {
	raw := strings.ReplaceAll(string(data), "\r\n", "\n")
	if !strings.HasPrefix(raw, "---\n") {
		return header{}, "", errors.New("invalid note header")
	}
	front, _, ok := strings.Cut(raw, "\n---\n")
	if !ok {
		return header{}, "", errors.New("invalid note header")
	}
	var h header
	if err := yaml.Unmarshal([]byte(strings.TrimPrefix(front, "---\n")), &h); err != nil {
		return header{}, "", err
	}
	page := knowledge.ParsePage(name, raw)
	h.Expires = expiry(page.Meta)
	return h, page.Body, nil
}

func mergeAliases(catalog, source []string) []string {
	var out []string
	out = append(out, catalog...)
	for _, alias := range source {
		if !slices.Contains(out, alias) {
			out = append(out, alias)
		}
	}
	return out
}

// AddImport records a resolved source folder for Sync. Adding the same folder
// again keeps one entry.
func AddImport(home, workspace, dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return err
	}
	st, err := os.Stat(resolved)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return errors.New("import folder must be a directory")
	}
	if !filepath.IsAbs(resolved) {
		return ErrUnbound
	}
	p, err := (Client{Home: home, Workspace: workspace, Reader: Owner}).Resolve()
	if err != nil {
		return err
	}
	if p.ID == "" {
		return ErrUnbound
	}
	unlock, err := lock(home)
	if err != nil {
		return err
	}
	defer unlock()
	ps, err := projects(home)
	if err != nil {
		return err
	}
	for i := range ps {
		if ps[i].ID != p.ID {
			continue
		}
		if slices.Contains(ps[i].Imports, resolved) {
			return nil
		}
		ps[i].Imports = append(ps[i].Imports, resolved)
		data, err := json.MarshalIndent(ps, "", "  ")
		if err != nil {
			return err
		}
		return webfiles.AtomicWriteMode(filepath.Join(home, "shared-memory.json"), append(data, '\n'), 0600)
	}
	return ErrUnbound
}
