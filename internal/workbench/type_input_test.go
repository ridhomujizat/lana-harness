//go:build darwin || linux

package workbench

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// IsShellProgram recognizes the shells REQ-WR-022 restores, with or without
// the login shell's leading "-", and refuses an agent or other program.
func TestIsShellProgram(t *testing.T) {
	for _, name := range []string{"sh", "bash", "zsh", "-zsh", "/bin/zsh", "/bin/-bash", "fish", "nu"} {
		if !IsShellProgram(name) {
			t.Fatalf("IsShellProgram(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"", "claude", "agy", "codex", "vim", "zsh5", "mysh"} {
		if IsShellProgram(name) {
			t.Fatalf("IsShellProgram(%q) = true, want false", name)
		}
	}
}

// Over the wire: the core advertises type_input and types the bytes into the
// pane; an older core answers ErrCoreOutdated without a request.
func TestTypeInputWire(t *testing.T) {
	home := shortHome(t)
	serve(t, home)
	c := mustClient(t, home)
	ctx := context.Background()
	h, err := c.Hello(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(h.Features, FeatureTypeInput) {
		t.Fatalf("hello features = %v", h.Features)
	}
	s, err := c.Create(ctx, CreateOptions{Command: []string{"/bin/sh"}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Kill(ctx, s.ID) }()
	stream, err := c.Attach(ctx, s.ID, "view")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	readReplay(t, stream)
	// The split quotes keep the echo from matching: only the shell's output
	// prints the marker.
	if err := c.TypeInput(ctx, s.ID, `echo typed-""here`+"\r"); err != nil {
		t.Fatal(err)
	}
	readUntil(t, stream, "typed-here", 5*time.Second)

	// The bytes must be one line plus a carriage return.
	for _, bad := range []string{"", "echo a\necho b\r", "echo a", "   \r"} {
		if err := c.TypeInput(ctx, s.ID, bad); err == nil {
			t.Fatalf("TypeInput(%.20q) succeeded", bad)
		}
	}
	if err := c.TypeInput(ctx, "nope", "echo x\r"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("TypeInput unknown = %v, want ErrNotFound", err)
	}

	old, _ := fakeCoreClient(t, []string{FeatureCreateInput})
	if err := old.TypeInput(ctx, "s1", "echo x\r"); !errors.Is(err, ErrCoreOutdated) {
		t.Fatalf("old core TypeInput = %v, want ErrCoreOutdated", err)
	}
}
