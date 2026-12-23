package claudemcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Server returns one entry of the mcpServers object in the JSON config file at
// path, or nil when the file or the entry is missing.
func Server(path, name string) (json.RawMessage, error) {
	_, servers, _, err := readServers(path)
	if err != nil {
		return nil, err
	}
	raw, _ := servers.get(name)
	return raw, nil
}

// EditServer replaces one entry of mcpServers with the result of edit, which
// gets the present entry or nil. A nil result removes the entry. Every other
// value in the file keeps its bytes. It takes Claude Code's own lock, and it
// writes through a symlink.
func EditServer(path, name string, edit func(json.RawMessage) (json.RawMessage, error)) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	release, err := lock(path+".lock", LockTimeout, LockStaleness)
	if errors.Is(err, ErrLockTimeout) {
		return errors.New(filepath.Base(path) + " is in use, try again")
	}
	if err != nil {
		return errors.New("could not lock " + filepath.Base(path))
	}
	defer release()
	doc, servers, mode, err := readServers(path)
	if err != nil {
		return err
	}
	old, had := servers.get(name)
	next, err := edit(old)
	if err != nil {
		return err
	}
	switch {
	case next == nil && !had, had && next != nil && rawEqual(old, next):
		return nil
	case next == nil:
		servers.remove(name)
	default:
		servers.set(name, next)
	}
	servers.newline = false
	var out bytes.Buffer
	if err := json.Indent(&out, servers.encode(), "  ", "  "); err != nil {
		return err
	}
	doc.set(mcpKey, out.Bytes())
	return atomicWrite(path, doc.encode(), mode)
}

func readServers(path string) (doc, servers *object, mode fs.FileMode, err error) {
	name := filepath.Base(path)
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		empty := func() *object { return &object{values: map[string]json.RawMessage{}, newline: true} }
		return empty(), empty(), 0o600, nil
	}
	if err != nil {
		return nil, nil, 0, err
	}
	if !info.Mode().IsRegular() || info.Size() > MaxConfigSize {
		return nil, nil, 0, errors.New(name + " cannot be read")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, 0, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		data = []byte("{}\n")
	}
	// The decoder error may quote file content; it is not passed on.
	if doc, err = decodeObject(data); err != nil {
		return nil, nil, 0, errors.New(name + " is not valid JSON")
	}
	raw, ok := doc.get(mcpKey)
	if !ok {
		raw = json.RawMessage("{}")
	}
	if servers, err = decodeObject(raw); err != nil {
		return nil, nil, 0, errors.New(mcpKey + " in " + name + " is not an object")
	}
	return doc, servers, info.Mode().Perm(), nil
}
