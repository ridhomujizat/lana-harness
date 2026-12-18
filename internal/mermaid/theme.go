package mermaid

import "strings"

const themeFont = "Geist, -apple-system, sans-serif"

type themePalette struct {
	name       string
	bg         string
	fg         string
	muted      string
	line       string
	surface    string
	surfaceAlt string
	border     string
	accent     string
	font       string
	radius     string
}

var (
	lightPalette = themePalette{
		name:       ThemeLight,
		bg:         "transparent",
		fg:         "#1f1f1f",
		muted:      "#6e6e6e",
		line:       "#4a4a4a",
		surface:    "#f4f3f0",
		surfaceAlt: "#ebe9e4",
		border:     "#c9c6bf",
		accent:     "#2f6feb",
		font:       themeFont,
		radius:     "6px",
	}
	darkPalette = themePalette{
		name:       ThemeDark,
		bg:         "transparent",
		fg:         "#e8e6e1",
		muted:      "#9a968e",
		line:       "#b8b4ac",
		surface:    "#262522",
		surfaceAlt: "#2f2d2a",
		border:     "#4a4743",
		accent:     "#6ea0ff",
		font:       themeFont,
		radius:     "6px",
	}
)

func paletteFor(theme string) (themePalette, error) {
	switch theme {
	case "", ThemeLight:
		return lightPalette, nil
	case ThemeDark:
		return darkPalette, nil
	default:
		return themePalette{}, ErrInvalidTheme
	}
}

// applyTheme prefixes the root <svg> style attribute with concrete --pele-*
// custom properties, so Pele's var(--pele-*) defaults resolve without a DOM.
func applyTheme(svg string, palette themePalette) string {
	start := strings.Index(svg, "<svg")
	if start < 0 {
		return svg
	}
	end := tagEnd(svg, start)
	if end < 0 {
		return svg
	}
	vars := paletteCSSVars(palette)
	tag := svg[start:end]
	const stylePrefix = `style="`
	if i := strings.Index(tag, stylePrefix); i >= 0 {
		at := start + i + len(stylePrefix)
		return svg[:at] + vars + ";" + svg[at:]
	}
	at := end
	if strings.HasSuffix(tag, "/") {
		at--
	}
	return svg[:at] + ` style="` + vars + `"` + svg[at:]
}

func paletteCSSVars(p themePalette) string {
	var b strings.Builder
	b.WriteString("--pele-bg:")
	b.WriteString(p.bg)
	b.WriteString(";--pele-fg:")
	b.WriteString(p.fg)
	b.WriteString(";--pele-muted:")
	b.WriteString(p.muted)
	b.WriteString(";--pele-line:")
	b.WriteString(p.line)
	b.WriteString(";--pele-surface:")
	b.WriteString(p.surface)
	b.WriteString(";--pele-surface-alt:")
	b.WriteString(p.surfaceAlt)
	b.WriteString(";--pele-border:")
	b.WriteString(p.border)
	b.WriteString(";--pele-accent:")
	b.WriteString(p.accent)
	b.WriteString(";--pele-font:")
	b.WriteString(p.font)
	b.WriteString(";--pele-radius:")
	b.WriteString(p.radius)
	return b.String()
}

// tagEnd returns the index of the closing > of the tag starting at start,
// ignoring > inside quoted attribute values.
func tagEnd(s string, start int) int {
	var quote byte
	for i := start; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '>':
			return i
		}
	}
	return -1
}
