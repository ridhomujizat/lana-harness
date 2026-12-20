package roommemory

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRoomMemoryLifecycle(t *testing.T) {
	s := New(t.TempDir())
	tick := time.UnixMilli(1000)
	s.now = func() time.Time { tick = tick.Add(time.Second); return tick }
	old, err := s.Add("career", KindFact, "Target nego: Rp 30 jt.", "dana", "d_1", "")
	if err != nil {
		t.Fatal(err)
	}
	newer, err := s.Add("career", KindFact, "Target nego: Rp 31 jt.", "dana", "d_2", "target nego: rp 30 jt.")
	if err != nil {
		t.Fatal(err)
	}
	notes, _ := s.List("career")
	if len(notes) != 2 || notes[0].ID != newer.ID || notes[1].ReplacedBy != newer.ID || notes[1].ValidUntil == 0 {
		t.Fatalf("notes=%+v", notes)
	}
	if p := s.Prompt("career", 4000); !strings.Contains(p, "31 jt") || strings.Contains(p, "30 jt") {
		t.Fatalf("prompt=%q", p)
	}
	kind := KindDecision
	if _, err := s.Update("career", old.ID, &kind, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("career", old.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("career", old.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete err=%v", err)
	}
	if _, err := s.Add("career", "wish", "x", "", "owner", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad kind err=%v", err)
	}
	if _, err := s.Add("career", KindFact, strings.Repeat("a", MaxText+1), "", "owner", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("long text err=%v", err)
	}
	if _, err := s.List("../x"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad team err=%v", err)
	}
	if notes, _ := New(t.TempDir()).List("empty"); len(notes) != 0 {
		t.Fatalf("empty room=%+v", notes)
	}
}

func TestRoomMemoryDeduplicatesNotesAndPrompt(t *testing.T) {
	s := New(t.TempDir())
	tick := time.UnixMilli(1000)
	s.now = func() time.Time { tick = tick.Add(time.Second); return tick }

	unique, err := s.Add("alpha", KindDecision, "Ship release on Friday.", "dana", "d_1", "")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		if _, err := s.Add("alpha", KindFact, "  Build   uses   Go  1.26  ", "budi", "d_2", ""); err != nil {
			t.Fatal(err)
		}
	}
	notes, err := s.List("alpha")
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 2 {
		t.Fatalf("stored notes = %d, want 2 (unique + deduplicated fact)", len(notes))
	}
	p := s.Prompt("alpha", 4000)
	if !strings.Contains(p, unique.Text) {
		t.Fatalf("prompt dropped unique decision: %q", p)
	}
	if got := strings.Count(p, "Build"); got != 1 {
		t.Fatalf("prompt contains %d duplicate facts, want 1: %q", got, p)
	}
	if strings.Index(p, unique.Text) > strings.Index(p, "Build") {
		t.Fatalf("decision should appear before fact: %q", p)
	}

	// Pre-existing duplicates on disk are also collapsed by Prompt.
	dupNotes := []Note{
		{ID: "n_u", Kind: KindDecision, Text: "Keep SQLite WAL enabled.", Agent: "dana", CreatedAt: 1000, UpdatedAt: 1000},
	}
	for i := 0; i < 12; i++ {
		ts := int64(2000 + i*100)
		dupNotes = append(dupNotes, Note{
			ID: "n_d" + string(rune('a'+i)), Kind: KindFact, Text: "Repeated note text here. " + strings.Repeat("x", 360),
			Agent: "budi", CreatedAt: ts, UpdatedAt: ts,
		})
	}
	if err := s.save("legacy", dupNotes); err != nil {
		t.Fatal(err)
	}
	lp := s.Prompt("legacy", 4000)
	if !strings.Contains(lp, "Keep SQLite WAL enabled.") {
		t.Fatalf("legacy prompt dropped unique decision: %q", lp)
	}
	if got := strings.Count(lp, "Repeated note text here."); got != 1 {
		t.Fatalf("legacy prompt contains %d duplicates, want 1: %q", got, lp)
	}
}
