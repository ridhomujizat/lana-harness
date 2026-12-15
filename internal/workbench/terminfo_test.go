package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestEnsureTerminfoCompilesOnce(t *testing.T) {
	if _, err := exec.LookPath("tic"); err != nil {
		t.Skip("tic not available")
	}
	home := t.TempDir()
	dir, ok := ensureTerminfo(home)
	if !ok {
		t.Fatal("ensureTerminfo reported unavailable")
	}
	if want := filepath.Join(home, "terminfo"); dir != want {
		t.Fatalf("dir = %q, want %q", dir, want)
	}
	entry := ""
	for _, name := range terminfoEntryNames {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			entry = p
			break
		}
	}
	if entry == "" {
		t.Fatalf("no xterm-256color-sixel entry in %s", dir)
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(entry, old, old); err != nil {
		t.Fatal(err)
	}
	dir2, ok2 := ensureTerminfo(home)
	if !ok2 || dir2 != dir {
		t.Fatalf("second ensureTerminfo = %q, %v; want %q, true", dir2, ok2, dir)
	}
	st, err := os.Stat(entry)
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Truncate(time.Second).Equal(old) {
		t.Fatalf("entry was recompiled: mod time %v, want %v", st.ModTime(), old)
	}
}

func TestCodexTermEnv(t *testing.T) {
	if _, err := exec.LookPath("tic"); err != nil {
		t.Skip("tic not available")
	}
	home := t.TempDir()
	t.Setenv("TERMINFO_DIRS", "/system/terminfo")
	env := codexTermEnv(home, []string{"A=1"})
	if v, _ := lookupEnv(env, "TERM"); v != "xterm-256color-sixel" {
		t.Errorf("TERM = %q, want xterm-256color-sixel", v)
	}
	if v, _ := lookupEnv(env, "TERMINFO_DIRS"); v != filepath.Join(home, "terminfo")+":/system/terminfo" {
		t.Errorf("TERMINFO_DIRS = %q", v)
	}
	if v, _ := lookupEnv(env, "A"); v != "1" {
		t.Errorf("A = %q, want 1", v)
	}
	env = codexTermEnv(home, []string{"TERM=screen"})
	if v, _ := lookupEnv(env, "TERM"); v != "screen" {
		t.Errorf("TERM = %q, want screen", v)
	}
	if _, found := lookupEnv(env, "TERMINFO_DIRS"); found {
		t.Errorf("TERMINFO_DIRS added to env that already sets TERM")
	}
}
