package workbench

// imageFilter drops inline image escape sequences from a pty stream before the
// ring keeps it. SIXEL (a DCS string ending in "q") and iTerm2 inline images
// (an OSC 1337 string whose payload starts with "File=") carry hundreds of KB
// of picture data. A replay has no use for them, and a ring trimmed in the
// middle of one would print the remaining base64 or sixel bytes as text. Every
// other escape sequence passes through unchanged. The state is kept across
// writes because a sequence can be split between reads from the pty.
type imageFilter struct {
	state uint8
	esc   bool   // inside a string, after ESC: ESC \ ends it
	buf   []byte // candidate bytes held until the sequence is identified
	match int    // how many bytes of the selector or "File=" matched
}

const (
	filterText uint8 = iota
	filterEsc
	filterOscIdent
	filterOscFile
	filterOscImage
	filterOscPass
	filterDcsIdent
	filterDcsImage
	filterDcsPass
)

// filter appends p to dst with image sequences removed and returns the result.
func (f *imageFilter) filter(dst, p []byte) []byte {
	for _, b := range p {
		switch f.state {
		case filterText:
			if b == 0x1b {
				f.state = filterEsc
				continue
			}
			dst = append(dst, b)

		case filterEsc:
			f.state = filterText
			switch b {
			case ']':
				f.buf = append(f.buf[:0], 0x1b, ']')
				f.match = 0
				f.state = filterOscIdent
			case 'P':
				f.buf = append(f.buf[:0], 0x1b, 'P')
				f.state = filterDcsIdent
			case 0x1b:
				dst = append(dst, 0x1b)
				f.state = filterEsc
			default:
				dst = append(dst, 0x1b, b)
			}

		case filterOscIdent:
			const selector = "1337"
			switch {
			case f.match < len(selector) && b == selector[f.match]:
				f.buf = append(f.buf, b)
				f.match++
			case b == ';' && f.match == len(selector):
				f.buf = append(f.buf, b)
				f.match = 0
				f.state = filterOscFile
			case b == 0x07:
				f.buf = append(f.buf, b)
				dst = append(dst, f.buf...)
				f.buf = f.buf[:0]
				f.state = filterText
			case b == 0x1b:
				dst = append(dst, f.buf...)
				f.buf = f.buf[:0]
				f.state = filterOscPass
				f.esc = true
			default:
				f.buf = append(f.buf, b)
				dst = append(dst, f.buf...)
				f.buf = f.buf[:0]
				f.state = filterOscPass
			}

		case filterOscFile:
			const key = "File="
			if f.match < len(key) && b == key[f.match] {
				f.buf = append(f.buf, b)
				f.match++
				if f.match == len(key) {
					f.buf = f.buf[:0]
					f.match = 0
					f.esc = false
					f.state = filterOscImage
				}
				continue
			}
			// Not an image string: pass the whole OSC through.
			switch b {
			case 0x07:
				f.buf = append(f.buf, b)
				dst = append(dst, f.buf...)
				f.buf = f.buf[:0]
				f.state = filterText
			case 0x1b:
				dst = append(dst, f.buf...)
				f.buf = f.buf[:0]
				f.state = filterOscPass
				f.esc = true
			default:
				f.buf = append(f.buf, b)
				dst = append(dst, f.buf...)
				f.buf = f.buf[:0]
				f.state = filterOscPass
			}

		case filterOscImage:
			if f.esc {
				if b == '\\' {
					f.esc = false
					f.state = filterText
					continue
				}
				f.esc = false
			}
			switch b {
			case 0x07:
				f.state = filterText
			case 0x1b:
				f.esc = true
			}

		case filterOscPass:
			if f.esc {
				if b == '\\' {
					dst = append(dst, 0x1b, '\\')
					f.esc = false
					f.state = filterText
					continue
				}
				dst = append(dst, 0x1b)
				f.esc = false
			}
			switch b {
			case 0x07:
				dst = append(dst, b)
				f.state = filterText
			case 0x1b:
				f.esc = true
			default:
				dst = append(dst, b)
			}

		case filterDcsIdent:
			switch {
			case b >= 0x40 && b <= 0x7e:
				if b == 'q' {
					f.buf = f.buf[:0]
					f.esc = false
					f.state = filterDcsImage
					continue
				}
				f.buf = append(f.buf, b)
				dst = append(dst, f.buf...)
				f.buf = f.buf[:0]
				f.state = filterDcsPass
			case b == 0x1b:
				dst = append(dst, f.buf...)
				f.buf = f.buf[:0]
				f.state = filterDcsPass
				f.esc = true
			case b >= 0x20 && b <= 0x3f && len(f.buf) < 64:
				f.buf = append(f.buf, b)
			default:
				f.buf = append(f.buf, b)
				dst = append(dst, f.buf...)
				f.buf = f.buf[:0]
				f.state = filterDcsPass
			}

		case filterDcsImage:
			if f.esc {
				if b == '\\' {
					f.esc = false
					f.state = filterText
					continue
				}
				f.esc = false
			}
			if b == 0x1b {
				f.esc = true
			}

		case filterDcsPass:
			if f.esc {
				if b == '\\' {
					dst = append(dst, 0x1b, '\\')
					f.esc = false
					f.state = filterText
					continue
				}
				dst = append(dst, 0x1b)
				f.esc = false
			}
			if b == 0x1b {
				f.esc = true
			} else {
				dst = append(dst, b)
			}
		}
	}
	return dst
}
