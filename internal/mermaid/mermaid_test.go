package mermaid

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// TestPeleVersionMatchesWeb keeps the daemon bundle and the web UI copy in
// step.
func TestPeleVersionMatchesWeb(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "web", "ui", "package.json"))
	if err != nil {
		t.Fatalf("read web/ui/package.json: %v", err)
	}
	var pkg struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		t.Fatalf("decode web/ui/package.json: %v", err)
	}
	if got := pkg.Dependencies["pele"]; got != PeleVersion {
		t.Fatalf("web/ui/package.json pele = %q, want %q", got, PeleVersion)
	}
	firstLine, _, _ := strings.Cut(peleBundle, "\n")
	if !strings.Contains(firstLine, "Pele "+PeleVersion) {
		t.Fatalf("bundle first line = %q, want it to contain %q", firstLine, "Pele "+PeleVersion)
	}
}

func TestRenderDiagramTypes(t *testing.T) {
	cases := []struct {
		name   string
		source string
	}{
		{
			name: "flowchart",
			source: "flowchart TD\n" +
				"  A[Start] --> B[End]\n",
		},
		{
			name: "sequence",
			source: "sequenceDiagram\n" +
				"  Alice->>Bob: Hello\n" +
				"  Bob-->>Alice: Hi\n",
		},
		{
			name: "pie",
			source: "pie\n" +
				"  title Pets\n" +
				"  \"Dogs\" : 3\n" +
				"  \"Cats\" : 2\n",
		},
	}
	r := NewRenderer()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := r.Render(context.Background(), tc.source, "")
			if err != nil {
				t.Fatalf("Render: %v", err)
			}
			if !strings.Contains(result.SVG, "<svg") {
				t.Fatalf("SVG does not contain an <svg> tag: %q", result.SVG[:min(len(result.SVG), 120)])
			}
			if result.Width <= 0 || result.Height <= 0 {
				t.Fatalf("width/height = %v/%v, want both > 0", result.Width, result.Height)
			}
			if result.Type == "" {
				t.Fatal("type is empty")
			}
		})
	}
}

func TestDarkThemeUsesDarkForeground(t *testing.T) {
	r := NewRenderer()
	result, err := r.Render(context.Background(), "flowchart TD\n  A --> B\n", ThemeDark)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(result.SVG, darkPalette.fg) {
		t.Fatalf("dark SVG does not contain dark fg %q", darkPalette.fg)
	}
	if !strings.Contains(result.SVG, "--pele-fg:"+darkPalette.fg) {
		t.Fatalf("dark SVG root style does not declare --pele-fg: %s", darkPalette.fg)
	}
}

func TestSyntaxError(t *testing.T) {
	r := NewRenderer()
	_, err := r.Render(context.Background(), "flowchart TD\n  A[unclosed --> B\n", ThemeLight)
	if err == nil {
		t.Fatal("Render succeeded on a broken diagram")
	}
	var syntax *SyntaxError
	if !errors.As(err, &syntax) {
		t.Fatalf("error = %T %v, want *SyntaxError", err, err)
	}
	if syntax.Message == "" {
		t.Fatal("SyntaxError message is empty")
	}
	if syntax.Code == "" {
		t.Fatal("SyntaxError code is empty")
	}

	// errors.As into the value type works too.
	var value SyntaxError
	if !errors.As(err, &value) {
		t.Fatal("errors.As into SyntaxError value failed")
	}
	if value != *syntax {
		t.Fatalf("value SyntaxError = %+v, want %+v", value, *syntax)
	}
}

func TestOversizeSourceReturnsErrTooLarge(t *testing.T) {
	r := NewRenderer()
	source := strings.Repeat("a", MaxSourceBytes+1)
	_, err := r.Render(context.Background(), source, "")
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("error = %v, want ErrTooLarge", err)
	}
}

func TestInvalidTheme(t *testing.T) {
	r := NewRenderer()
	_, err := r.Render(context.Background(), "flowchart TD\n  A --> B\n", "sepia")
	if !errors.Is(err, ErrInvalidTheme) {
		t.Fatalf("error = %v, want ErrInvalidTheme", err)
	}
}

func TestCacheHitDoesNotRunJS(t *testing.T) {
	r := NewRenderer()
	source := "flowchart TD\n  CacheHit --> Result\n"
	first, err := r.Render(context.Background(), source, ThemeLight)
	if err != nil {
		t.Fatalf("first Render: %v", err)
	}
	runs := r.runs.Load()
	if runs != 1 {
		t.Fatalf("runs after first render = %d, want 1", runs)
	}

	second, err := r.Render(context.Background(), source, "")
	if err != nil {
		t.Fatalf("second Render: %v", err)
	}
	if second != first {
		t.Fatalf("cached result = %+v, want %+v", second, first)
	}
	if got := r.runs.Load(); got != runs {
		t.Fatalf("runs after cache hit = %d, want %d", got, runs)
	}
}

func TestConcurrentRenders(t *testing.T) {
	r := NewRenderer()
	const goroutines = 8
	const perGoroutine = 4

	var wg sync.WaitGroup
	errs := make(chan error, goroutines*perGoroutine)
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				theme := ThemeLight
				if (g+i)%2 == 1 {
					theme = ThemeDark
				}
				source := fmt.Sprintf("flowchart TD\n  A%d_%d --> B%d_%d\n", g, i, g, i)
				result, err := r.Render(context.Background(), source, theme)
				if err != nil {
					errs <- err
					continue
				}
				if result.Width <= 0 || result.Height <= 0 {
					errs <- fmt.Errorf("render %d/%d: width/height = %v/%v", g, i, result.Width, result.Height)
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent Render: %v", err)
	}
}
