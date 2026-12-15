package workbench

import (
	"strings"
	"testing"
)

// TestRingDropsItermImages checks that iTerm2 inline image OSC strings,
// terminated by BEL or ST, are not kept in a replay.
func TestRingDropsItermImages(t *testing.T) {
	payload := strings.Repeat("QUJDREVG", 64)
	bel := "\x1b]1337;File=name=Zm9v;size=3;inline=1:" + payload + "\a"
	st := "\x1b]1337;File=name=Zm9v:QUJD\x1b\\"

	r := newRing(4096)
	r.mark(80, 24)
	r.write([]byte("before" + bel + "middle" + st + "after"))

	want := string(sizeMarker(80, 24)) + "beforemiddleafter" + replayEndMarker
	if got := string(r.snapshot()); got != want {
		t.Fatalf("snapshot = %q, want %q", got, want)
	}
}

// TestRingDropsSixel checks that SIXEL DCS strings are not kept, with or
// without parameters before the "q".
func TestRingDropsSixel(t *testing.T) {
	body := strings.Repeat("#0;2~", 128)
	r := newRing(4096)
	r.write([]byte("a\x1bPq" + body + "\x1b\\b\x1bP0;1;0q" + body + "\x1b\\c"))

	want := "abc" + replayEndMarker
	if got := string(r.snapshot()); got != want {
		t.Fatalf("snapshot = %q, want %q", got, want)
	}
}

// TestRingDropsImagesSplitAcrossWrites checks that image sequences split at
// any byte boundary, including the header and terminator, stay out of the
// replay and the text around them stays in order.
func TestRingDropsImagesSplitAcrossWrites(t *testing.T) {
	img := "\x1b]1337;File=name=Zm9v;inline=1:" + strings.Repeat("QUJD", 32) + "\x07"
	sixel := "\x1bP0;1;0q" + strings.Repeat("#0;2~", 32) + "\x1b\\"

	r := newRing(4096)
	r.write([]byte("a"))
	for i := 0; i < len(img); i++ {
		r.write([]byte(img[i : i+1]))
	}
	r.write([]byte("b"))
	for i := 0; i < len(sixel); i++ {
		r.write([]byte(sixel[i : i+1]))
	}
	r.write([]byte("c"))

	want := "abc" + replayEndMarker
	if got := string(r.snapshot()); got != want {
		t.Fatalf("snapshot = %q, want %q", got, want)
	}
}

// TestRingKeepsOtherSequences checks that escape sequences that are not
// images pass through unchanged, including other OSC 1337 strings and DCS
// strings with a final byte other than "q".
func TestRingKeepsOtherSequences(t *testing.T) {
	seqs := []string{
		"\x1b[31mred\x1b[0m",
		"\x1b]0;window title\x07",
		"\x1b]7;file://host/tmp\x1b\\",
		"\x1b]1337;SetMark\x07",
		"\x1b]1337;SetMark\x1b\\",
		"\x1b]1337;FileX\x07",
		"\x1b]133;File=x\x07",
		"\x1bPfoo\x1b\\",
		"\x1bP1$rresponse\x1b\\",
	}
	for _, seq := range seqs {
		r := newRing(1024)
		r.write([]byte(seq))
		want := seq + replayEndMarker
		if got := string(r.snapshot()); got != want {
			t.Fatalf("sequence %q: snapshot = %q, want %q", seq, got, want)
		}
	}
}

// TestRingKeepsOtherSequencesSplit checks that non-image escape sequences
// split byte by byte are replayed whole.
func TestRingKeepsOtherSequencesSplit(t *testing.T) {
	seqs := []string{
		"\x1b]0;title\x07",
		"\x1b]7;file://host/tmp\x1b\\",
		"\x1b]1337;SetMark\x07",
		"\x1bPfoo\x1b\\",
	}
	for _, seq := range seqs {
		r := newRing(1024)
		for i := 0; i < len(seq); i++ {
			r.write([]byte(seq[i : i+1]))
		}
		want := seq + replayEndMarker
		if got := string(r.snapshot()); got != want {
			t.Fatalf("sequence %q: snapshot = %q, want %q", seq, got, want)
		}
	}
}

// TestRingDropsIncompleteImage checks that an image header cut off at the end
// of the stream is not replayed as text.
func TestRingDropsIncompleteImage(t *testing.T) {
	for _, tail := range []string{
		"\x1b]1337;File=",
		"\x1b]1337;Fil",
		"\x1b]13",
		"\x1bP0;1;0q#0;2~",
		"\x1bP0;",
	} {
		r := newRing(1024)
		r.write([]byte("text" + tail))
		want := "text" + replayEndMarker
		if got := string(r.snapshot()); got != want {
			t.Fatalf("tail %q: snapshot = %q, want %q", tail, got, want)
		}
	}
}

// TestRingTrimsAfterDroppingImages checks that trimming applies to the bytes
// left after image sequences are removed.
func TestRingTrimsAfterDroppingImages(t *testing.T) {
	img := "\x1b]1337;File=name=Zm9v:QUJD\a"
	r := newRing(8)
	r.write([]byte("abcdef" + img + "ghij"))

	want := "cdefghij" + replayEndMarker
	if got := string(r.snapshot()); got != want {
		t.Fatalf("snapshot = %q, want %q", got, want)
	}
}

// TestRingImageOnlyWrite checks that a stream holding only an image leaves
// the replay with just the replay-end marker.
func TestRingImageOnlyWrite(t *testing.T) {
	r := newRing(1024)
	r.write([]byte("\x1bPq#0;2~\x1b\\"))
	if got := string(r.snapshot()); got != replayEndMarker {
		t.Fatalf("snapshot = %q, want %q", got, replayEndMarker)
	}
}
