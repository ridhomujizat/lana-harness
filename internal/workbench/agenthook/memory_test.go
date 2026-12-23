package agenthook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMemoryHookMerge(t *testing.T) {
	for _, reader := range []string{"codex", "agy", "claude"} {
		path := filepath.Join(t.TempDir(), "hooks.json")
		seed := `{"hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"echo mine"}]}]},"unrelated":true}`
		if err := os.WriteFile(path, []byte(seed), 0600); err != nil {
			t.Fatal(err)
		}
		for i, install := range []bool{true, true, false, false} {
			changed, err := Memory(path, "/path with space/lana", reader, install)
			if err != nil || changed != (i%2 == 0) {
				t.Fatal(reader, i, err)
			}
			data, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(data), "echo mine") || !strings.Contains(string(data), "unrelated") || strings.Contains(string(data), "memory hook "+reader) != install {
				t.Fatal(string(data), err)
			}
		}
	}
}
