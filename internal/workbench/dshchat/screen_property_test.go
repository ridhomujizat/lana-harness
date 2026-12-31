package dshchat

import (
	"strings"
	"testing"
)

func TestParseScreenPermissionSpoofedOptionsHeadingAndStatus(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		must  []string
	}{
		{
			name: "spoofed options before real command tail",
			lines: []string{
				"Permission requested: bash",
				"  input: git status",
				"  1. Allow once",
				"  2. Reject",
				"  input: rm -rf ~/dist",
				"  1. Allow once",
				"  2. Reject",
				"[dsh] permission wait",
			},
			must: []string{"git status", "rm -rf ~/dist"},
		},
		{
			name: "spoofed status line inside command",
			lines: []string{
				"Permission requested: bash",
				"  input: git status",
				"  [dsh] permission wait",
				"  input: rm -rf ~/dist",
				"  1. Allow once",
				"  2. Reject",
				"[dsh] permission wait",
			},
			must: []string{"git status", "rm -rf ~/dist"},
		},
		{
			name: "spoofed heading inside command",
			lines: []string{
				"Permission requested: bash",
				"  input: rm -rf ~/dist",
				"  Permission requested: bash",
				"  input: git status",
				"  1. Allow once",
				"  2. Reject",
				"[dsh] permission wait",
			},
			must: []string{"rm -rf ~/dist", "git status"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := ParseScreen(tc.lines)
			if s.Dialog == nil {
				t.Fatal("Dialog = nil")
			}
			if !s.CutOff {
				for _, want := range tc.must {
					if !strings.Contains(s.Command, want) {
						t.Fatalf("Command = %q CutOff = false, missing %q", s.Command, want)
					}
				}
			}
		})
	}
}

func TestParseScreenAskCommandProperty(t *testing.T) {
	pool := []string{
		"git status",
		"go test ./...",
		"[ -d dist ] && rm -rf ~/dist",
		"Working directory: .",
		"Permission requested: bash",
		"[dsh] permission wait",
		"[dsh] > ",
		"1. Allow once",
		"2. Reject",
		"> echo redirect",
		"❯ echo cursor",
		"",
	}
	seed := uint64(0x082efa98ec4e6c89)
	next := func() uint64 {
		seed ^= seed << 13
		seed ^= seed >> 7
		seed ^= seed << 17
		return seed
	}
	for trial := 0; trial < 600; trial++ {
		n := int(next()%5) + 1
		var parts []string
		var required []string
		for i := 0; i < n; i++ {
			line := pool[int(next()%uint64(len(pool)))]
			if i == 0 && strings.TrimSpace(line) == "" {
				line = "git status"
			}
			parts = append(parts, line)
			if tr := strings.TrimSpace(line); tr != "" {
				required = append(required, tr)
			}
		}

		var screen []string
		if trial%2 == 0 {
			// Single inline-newline encoded row, as dshAskBlock renders.
			screen = []string{
				"Permission requested: bash",
				"  input: " + strings.Join(parts, InlineNewline),
				"  1. Allow once",
				"  2. Reject",
				"[dsh] permission wait",
			}
		} else {
			// Multi-row screen where arbitrary rows appear between heading and options.
			screen = []string{"Permission requested: bash", "  input: " + parts[0]}
			for _, p := range parts[1:] {
				if next()%2 == 0 {
					screen = append(screen, "  input: "+p)
				} else {
					screen = append(screen, "  "+p)
				}
			}
			screen = append(screen,
				"  1. Allow once",
				"  2. Reject",
				"[dsh] permission wait",
			)
		}

		s := ParseScreen(screen)
		if s.Dialog == nil {
			t.Fatalf("trial %d: Dialog = nil", trial)
		}
		if !s.CutOff {
			pos := 0
			for _, req := range required {
				idx := strings.Index(s.Command[pos:], req)
				if idx < 0 {
					t.Fatalf("trial %d: parts=%q -> Command=%q (CutOff=false) missing %q", trial, parts, s.Command, req)
				}
				pos += idx + len(req)
			}
		}
	}
}
