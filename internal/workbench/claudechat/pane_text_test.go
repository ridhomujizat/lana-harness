package claudechat

import (
	"bytes"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestCleanPaneTextTable(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "hello world", "hello world"},
		{"multiline", "line one\nline two\ttabbed", "line one\nline two\ttabbed"},
		{"crlf", "a\r\nb", "a\nb"},
		{"cr", "a\rb", "a\nb"},
		{"paste end middle", "safe\x1b[201~!rm -rf ~/x", "safe!rm -rf ~/x"},
		{"paste end at end", "safe\x1b[201~", "safe"},
		{"paste end split", "a\x1b[201~!rm\x1b[200~b", "a!rmb"},
		{"incomplete csi", "hello\x1b[20", "hello"},
		{"lone esc", "hello\x1b", "hello"},
		{"lone esc only", "\x1b", ""},
		{"c1 csi utf8", "\u009b201~!rm -rf ~/x", "!rm -rf ~/x"},
		{"c1 csi raw byte", "\x9b201~!rm -rf ~/x", "!rm -rf ~/x"},
		{"c1 csi shift tab", "a\u009bZb", "ab"},
		{"shift tab", "a\x1b[Zb", "ab"},
		{"nul", "a\x00b", "ab"},
		{"ctrl c", "a\x03b", "ab"},
		{"del", "a\x7fb", "ab"},
		{"c1 control", "a\u0085b\u0086c", "abc"},
		{"osc bel", "\x1b]0;title\x07x", "x"},
		{"osc st", "\x1b]0;title\x1b\\x", "x"},
		{"dcs st", "\x1bPpayload\x1b\\x", "x"},
		{"apc c1 utf8", "\u009fpayload\u009cx", "x"},
		{"esc two byte", "a\x1b7b", "ab"},
		{"newline and tab kept", "\x00a\nb\tc\x03", "a\nb\tc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CleanPaneText(tc.in); got != tc.want {
				t.Fatalf("CleanPaneText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestPasteBytesNeutralizesEscapeAndControl(t *testing.T) {
	const start = "\x1b[200~"
	const end = "\x1b[201~"
	cases := []struct {
		name  string
		text  string
		paths []string
		want  string
	}{
		{"paste end attack", "\x1b[201~!rm -rf ~/x", nil, "!rm -rf ~/x"},
		{"paste end shift tab", "\x1b[201~\x1b[Z", nil, ""},
		{"c1 attack", "\u009b201~!rm -rf ~/x", nil, "!rm -rf ~/x"},
		{"nul and ctrl", "a\x00b\x03c", nil, "abc"},
		{"crlf to newline", "a\r\nb", nil, "a\nb"},
		{"multi line", "line one\nline two", nil, "line one\nline two"},
		{"path controls", "hi", []string{"/a/\x1b[201~\x07b.png"}, "hi /a/b.png"},
		{"split attack", "a\x1b[20", []string{"1~b"}, "a '1~b'"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(PasteBytes(tc.text, tc.paths))
			if !strings.HasPrefix(got, start) || !strings.HasSuffix(got, end) {
				t.Fatalf("PasteBytes = %q, want bracketed paste", got)
			}
			body := got[len(start) : len(got)-len(end)]
			if body != tc.want {
				t.Fatalf("PasteBytes body = %q, want %q", body, tc.want)
			}
		})
	}
}

func FuzzPasteBytes(f *testing.F) {
	f.Add("hello", "/a/b.png")
	f.Add("\x1b[201~!rm -rf ~/x", "/a b/c.png")
	f.Add("\u009b201~\x1b[Z", "/x\x03y")
	f.Add("line\n\ttab", "")
	f.Fuzz(func(t *testing.T, text, path string) {
		out := PasteBytes(text, []string{path})
		const start = "\x1b[200~"
		const end = "\x1b[201~"
		if !bytes.HasPrefix(out, []byte(start)) || !bytes.HasSuffix(out, []byte(end)) {
			t.Fatalf("PasteBytes = %q, want bracketed paste", out)
		}
		body := out[len(start) : len(out)-len(end)]
		if bytes.Contains(body, []byte{0x1b}) {
			t.Fatalf("paste body %q holds ESC", body)
		}
		for i := 0; i < len(body); i++ {
			b := body[i]
			if b == '\n' || b == '\t' {
				continue
			}
			if b < 0x20 || b == 0x7f {
				t.Fatalf("paste body %q holds control byte 0x%02x", body, b)
			}
		}
		for i := 0; i < len(body); {
			r, size := utf8.DecodeRune(body[i:])
			if r == utf8.RuneError && size == 1 {
				t.Fatalf("paste body %q holds invalid UTF-8", body)
			}
			if (r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f)) && r != '\n' && r != '\t' {
				t.Fatalf("paste body %q holds control rune %U", body, r)
			}
			if unicode.IsControl(r) && r != '\n' && r != '\t' {
				t.Fatalf("paste body %q holds control rune %U", body, r)
			}
			i += size
		}
	})
}
