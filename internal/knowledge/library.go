package knowledge

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/secretlike"
)

const rulesFile = "KNOWLEDGE.md"
const maxRulesBytes = 32 << 10

// OpenSource accepts only regular, top-level source files. Never resolve a
// browser-supplied path against the whole knowledge directory.
func (v *Vault) OpenSource(rel string) (*os.File, error) {
	name, ok := strings.CutPrefix(rel, sourcesDir+"/")
	if !ok || !fs.ValidPath(name) || strings.ContainsAny(name, "/\\") || strings.HasPrefix(name, ".") || !sourceExts[strings.TrimPrefix(path.Ext(name), ".")] {
		return nil, fs.ErrNotExist
	}
	root, err := os.OpenRoot(v.root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	dir, err := root.Lstat(sourcesDir)
	if err != nil || !dir.IsDir() {
		return nil, fs.ErrNotExist
	}
	files, err := root.OpenRoot(sourcesDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = files.Close() }()
	st, err := files.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxSourceBytes {
		return nil, fs.ErrNotExist
	}
	return files.Open(name)
}

func (v *Vault) WikiRules() (core.WikiRules, error) {
	root, err := os.OpenRoot(v.root)
	if err != nil {
		return core.WikiRules{}, err
	}
	defer func() { _ = root.Close() }()
	st, err := root.Lstat(rulesFile)
	if err != nil || !st.Mode().IsRegular() {
		return core.WikiRules{}, fs.ErrNotExist
	}
	f, err := root.Open(rulesFile)
	if err != nil {
		return core.WikiRules{}, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxRulesBytes+1))
	if err != nil {
		return core.WikiRules{}, err
	}
	if len(data) > maxRulesBytes || !utf8.Valid(data) || secretlike.Match(string(data)) {
		return core.WikiRules{}, core.ErrInvalidRules
	}
	return rulesVersion(string(data)), nil
}

func rulesVersion(text string) core.WikiRules {
	return core.WikiRules{Text: text, Revision: fmt.Sprintf("%x", sha256.Sum256([]byte(text)))}
}

func (v *Vault) SaveWikiRules(in core.WikiRules) (core.WikiRules, error) {
	if strings.TrimSpace(in.Text) == "" || len(in.Text) > maxRulesBytes || !utf8.ValidString(in.Text) || secretlike.Match(in.Text) {
		return core.WikiRules{}, core.ErrInvalidRules
	}
	unlock, err := v.lock()
	if err != nil {
		return core.WikiRules{}, err
	}
	defer unlock()
	current, err := v.WikiRules()
	if err != nil {
		return core.WikiRules{}, err
	}
	if in.Revision != current.Revision {
		return core.WikiRules{}, core.ErrRulesChanged
	}
	if err := writeBytes(filepath.Join(v.root, rulesFile), []byte(in.Text)); err != nil {
		return core.WikiRules{}, err
	}
	return rulesVersion(in.Text), nil
}
