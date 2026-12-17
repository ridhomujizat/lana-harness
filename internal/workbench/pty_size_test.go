//go:build darwin || linux

package workbench

import (
	"testing"

	creackpty "github.com/creack/pty"
)

func TestPTYResizePixelSize(t *testing.T) {
	p, err := startPTY("/bin/cat", []string{"/bin/cat"}, "", nil, 80, 24, 640, 384)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		p.kill()
		_ = p.close()
		p.wait()
	})

	ws, err := creackpty.GetsizeFull(p.file)
	if err != nil {
		t.Fatalf("GetsizeFull: %v", err)
	}
	if ws.Cols != 80 || ws.Rows != 24 || ws.X != 640 || ws.Y != 384 {
		t.Fatalf("initial winsize = %+v, want 80x24 640x384", ws)
	}

	if err := p.resize(100, 40, 800, 600); err != nil {
		t.Fatalf("resize: %v", err)
	}
	ws, err = creackpty.GetsizeFull(p.file)
	if err != nil {
		t.Fatalf("GetsizeFull: %v", err)
	}
	if ws.Cols != 100 || ws.Rows != 40 || ws.X != 800 || ws.Y != 600 {
		t.Fatalf("resized winsize = %+v, want 100x40 800x600", ws)
	}
}
