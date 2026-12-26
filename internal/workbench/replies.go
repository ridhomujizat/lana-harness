package workbench

import "bytes"

// replyGate tracks the terminal queries a program asked, by the foreground
// process group that asked, so a client's DA1 or DSR-OK answer reaches the pty
// only while that process group still owns the terminal. A late answer from
// another client, or the replay of one, is dropped instead of being typed into
// the shell.
type replyGate struct {
	// open[kind] holds the asking foreground pgids, oldest first.
	open [2][]int
}

// Query kinds.
const (
	replyDA1 = 0
	replyDSR = 1
)

// replyQueueMax bounds the open queries kept per kind; a program that asks
// again and again drops its oldest ask.
const replyQueueMax = 16

// asked records that pgid asked the query of kind, keeping at most
// replyQueueMax entries.
func (g *replyGate) asked(kind, pgid int) {
	q := g.open[kind]
	if len(q) == replyQueueMax {
		copy(q, q[1:])
		q[len(q)-1] = pgid
	} else {
		q = append(q, pgid)
	}
	g.open[kind] = q
}

// take handles a reply of kind from pgid. It drops open asks from other pgids
// as stale; if pgid has an ask left, it consumes one and reports true, else it
// reports false and the reply must be dropped.
func (g *replyGate) take(kind, pgid int) bool {
	q := g.open[kind]
	n := 0
	for _, p := range q {
		if p == pgid {
			q[n] = p
			n++
		}
	}
	q = q[:n]
	if n == 0 {
		g.open[kind] = q
		return false
	}
	g.open[kind] = q[1:]
	return true
}

// filter scans b for complete DA1 answers (ESC [ ? <digits and ;> c) and
// DSR-OK answers (exactly ESC [ 0 n). Each reply is kept only when it answers
// an open ask of its kind from pgid; otherwise its bytes are dropped. All
// other bytes pass through unchanged and in order, as does an incomplete
// sequence at the end of b. It returns b itself when nothing was dropped.
func (g *replyGate) filter(b []byte, pgid int) []byte {
	if bytes.IndexByte(b, 0x1b) < 0 {
		return b
	}
	var out []byte
	dropped := false
	start := 0
scan:
	for i := 0; i < len(b); {
		if b[i] != 0x1b || i+1 >= len(b) || b[i+1] != '[' {
			i++
			continue
		}
		if i+2 >= len(b) {
			// An incomplete CSI at the end passes through.
			break
		}
		end, kind := 0, 0
		switch b[i+2] {
		case '?':
			j := i + 3
			for j < len(b) && (b[j] == ';' || (b[j] >= '0' && b[j] <= '9')) {
				j++
			}
			if j >= len(b) {
				// An incomplete DA1 answer at the end passes through.
				break scan
			}
			if j > i+3 && b[j] == 'c' {
				end, kind = j+1, replyDA1
			}
		case '0':
			if i+3 >= len(b) {
				// An incomplete DSR answer at the end passes through.
				break scan
			}
			if b[i+3] == 'n' {
				end, kind = i+4, replyDSR
			}
		}
		if end == 0 {
			i++
			continue
		}
		if g.take(kind, pgid) {
			i = end
			continue
		}
		if !dropped {
			out = make([]byte, 0, len(b))
			dropped = true
		}
		out = append(out, b[start:i]...)
		start = end
		i = end
	}
	if !dropped {
		return b
	}
	return append(out, b[start:]...)
}
