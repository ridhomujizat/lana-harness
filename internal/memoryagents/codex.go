package memoryagents

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

var (
	tomlHeader = regexp.MustCompile(`^\s*\[`)
	ownHeader  = regexp.MustCompile(`^\s*\[\s*mcp_servers\s*\.\s*(?:lana-memory|"lana-memory"|'lana-memory')\s*(?:\.[^\]]*)?\]\s*(?:#.*)?$`)
)

func readTOML(path string) (string, map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", map[string]any{}, nil
	}
	if err != nil {
		return "", nil, err
	}
	doc := map[string]any{}
	// The decoder error may quote file content; it is not passed on.
	if toml.Unmarshal(data, &doc) != nil {
		return "", nil, errors.New(filepath.Base(path) + " is not valid TOML")
	}
	return string(data), doc, nil
}

func codexServer(doc map[string]any) map[string]any {
	servers, _ := doc["mcp_servers"].(map[string]any)
	entry, _ := servers[serverName].(map[string]any)
	return entry
}

// editCodex replaces the lana-memory table of a Codex config.toml. The other
// lines keep their text and comments, and nothing is written unless the rest of
// the file still means the same.
func editCodex(path string, edit func(map[string]any) map[string]any) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	text, doc, err := readTOML(path)
	if err != nil {
		return err
	}
	old := codexServer(doc)
	next := edit(maps.Clone(old))
	if reflect.DeepEqual(old, next) {
		return nil
	}
	var keep []string
	own := false
	var tail []string // blank lines and comments that may belong to the next table
	for line := range strings.Lines(text) {
		if tomlHeader.MatchString(line) {
			own = ownHeader.MatchString(line)
			keep, tail = append(keep, tail...), nil
		}
		switch trimmed := strings.TrimSpace(line); {
		case !own:
			keep = append(keep, line)
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
			tail = append(tail, line)
		default:
			tail = nil
		}
	}
	out := strings.TrimRight(strings.Join(append(keep, tail...), ""), "\n")
	if out != "" {
		out += "\n"
	}
	if next != nil {
		block, err := toml.Marshal(map[string]any{"mcp_servers": map[string]any{serverName: next}})
		if err != nil {
			return err
		}
		if out != "" {
			out += "\n"
		}
		// The parent table may exist already, and TOML allows it only once.
		out += strings.TrimPrefix(string(block), "[mcp_servers]\n")
	}
	got := map[string]any{}
	if toml.Unmarshal([]byte(out), &got) != nil || !reflect.DeepEqual(withoutServer(got), withoutServer(doc)) ||
		(codexServer(got) == nil) != (next == nil) {
		return errors.New(filepath.Base(path) + " has lana-memory in a form that Lana cannot edit, remove it by hand first")
	}
	mode := os.FileMode(0600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return webfiles.AtomicWriteMode(path, []byte(out), mode)
}

// withoutServer returns doc without the lana-memory entry, for comparing the rest.
func withoutServer(doc map[string]any) map[string]any {
	out := maps.Clone(doc)
	servers, _ := doc["mcp_servers"].(map[string]any)
	rest := maps.Clone(servers)
	delete(rest, serverName)
	delete(out, "mcp_servers")
	if len(rest) > 0 {
		out["mcp_servers"] = rest
	}
	return out
}
